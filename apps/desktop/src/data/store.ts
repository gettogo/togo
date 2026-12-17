// The window's copy of the workspace. Takes the native side's events, keeps
// the live set, history pages, bodies and drafts, and publishes immutable
// snapshots. Plain TypeScript; the views read it through selectors.

import type { Port } from "../seam/port";
import { isRow, recoverKey, type Request } from "../seam/records";
import type { Entry, Event, Grow, Key, Local, Reply } from "../seam/types";
import { Reads } from "./reads";
import { baseText, growable, isMessage, withText } from "./text";
import type { Body, DraftState, History, Snapshot, Stored } from "./view";

export type Timers = {
  setTimeout(fn: () => void, ms: number): unknown
  clearTimeout(id: unknown): void
}
export type StoreOptions = {
  timers?: Timers
  // Pause before subscribing again after the bridge failed: doubles from base
  // up to max; after `attempts` retries fail in a row the store waits for retry().
  retry?: { base: number, max: number, attempts: number }
}

export interface Store {
  getSnapshot(): Snapshot
  subscribe(listener: () => void): () => void
  start(): void
  stop(): void
  retry(): void
  loadOlder(conversationId: string): void
  loadBody(messageId: string): void
  editDraft(conversationId: string, text: string): void
  saveDraft(conversationId: string): Promise<void>
  // Drops unsaved text and takes the saved version.
  discardDraft(conversationId: string): void
}

export const rowKey = (kind: string, id: string): string => `${kind}\u0000${id}`

type Staging = {
  type: "copy" | "batch", next: number,
  entries: Entry[], drafts: Local[], remove: Key[], grow: Grow[],
}

const EMPTY: Snapshot = Object.freeze({
  sync: "starting", connection: null, stream: null, hostId: null, epoch: null, cursor: null,
  rows: new Map(), incomplete: false, bodies: new Map(), history: new Map(), drafts: new Map(),
  gone: new Map(), helperChange: null,
})

const NO_DRAFT: DraftState = { saved: null, unsaved: null, base: null, saving: false, conflict: null, error: null }

export function createStore(port: Port, options: StoreOptions = {}): Store {
  return new WindowStore(port, options)
}

class WindowStore implements Store {
  private snap: Snapshot = EMPTY
  private listeners = new Set<() => void>()
  private timers: Timers
  private retryRule: { base: number, max: number, attempts: number }
  // Each subscribe attempt; events and replies of an older one are ignored.
  private attempt = 0
  private bound: string | null = null
  private buffer: Event[] = []
  private lastSeq = 0
  private staging: Staging | null = null
  private failures = 0
  private timer: unknown = null
  private running = false
  // Changes when the scope is lost, so draft replies from before are dropped.
  private scope = 0
  private reads: Reads

  constructor(private port: Port, options: StoreOptions) {
    this.timers = options.timers ?? {
      setTimeout: (fn, ms) => globalThis.setTimeout(fn, ms),
      clearTimeout: (id) => globalThis.clearTimeout(id as number),
    }
    this.retryRule = options.retry ?? { base: 250, max: 8_000, attempts: 8 }
    this.reads = new Reads(port, {
      snapshot: () => this.snap,
      stream: () => this.readable() ? this.bound : null,
      update: (patch) => this.publish(patch),
      broken: () => this.broken(this.attempt),
    })
  }

  getSnapshot = (): Snapshot => this.snap

  subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener)
    return () => { this.listeners.delete(listener) }
  }

  start(): void {
    if (this.running) return
    this.running = true
    this.resubscribe()
  }

  stop(): void {
    this.running = false
    this.attempt++
    this.bound = null
    this.reads.invalidate()
    if (this.timer !== null) this.timers.clearTimeout(this.timer)
    this.timer = null
  }

  retry(): void {
    if (!this.running) return this.start()
    this.failures = 0
    this.resubscribe()
  }

  loadOlder(conversationId: string): void { this.reads.older(conversationId) }
  loadBody(messageId: string): void { this.reads.body(messageId) }

  editDraft(conversationId: string, text: string): void {
    const d = this.snap.drafts.get(conversationId) ?? NO_DRAFT
    const unsaved = text === (d.saved?.text ?? "") && d.conflict === null ? null : text
    const base = d.unsaved === null ? d.saved?.rev ?? null : d.base
    this.setDraft(conversationId, { ...d, unsaved, base, error: null })
  }

  discardDraft(conversationId: string): void {
    const d = this.snap.drafts.get(conversationId)
    if (d) this.setDraft(conversationId, { ...d, unsaved: null, base: d.saved?.rev ?? null, conflict: null, error: null })
  }

  async saveDraft(conversationId: string): Promise<void> {
    const d = this.snap.drafts.get(conversationId)
    const stream = this.bound
    if (!d || d.unsaved === null || d.saving) return
    if (stream === null) return this.setDraft(conversationId, { ...d, error: "offline" })
    const text = d.unsaved
    const scope = this.scope
    this.setDraft(conversationId, { ...d, saving: true, error: null })
    let reply: Reply
    try {
      reply = await this.port.draft({ stream, conversationId, base: d.base, text })
    } catch {
      if (scope === this.scope) this.setDraft(conversationId, { ...this.draftOf(conversationId), saving: false, error: "busy" })
      return this.broken(this.attempt)
    }
    if (scope !== this.scope) return
    const now = this.draftOf(conversationId)
    if ("saved" in reply) {
      const unsaved = now.unsaved === text || now.unsaved === reply.saved.text ? null : now.unsaved
      this.setDraft(conversationId, { saved: reply.saved, unsaved, base: reply.saved.rev, saving: false, conflict: null, error: null })
    } else if ("error" in reply && reply.error === "conflict") {
      // Their version becomes the base; the text typed here stays unsaved.
      this.setDraft(conversationId, {
        ...now, saved: reply.current, unsaved: now.unsaved ?? text, base: reply.current.rev, saving: false, conflict: reply.current,
      })
    } else {
      this.setDraft(conversationId, { ...now, saving: false, error: "error" in reply ? reply.error : "busy" })
    }
  }

  // --- Stream

  private resubscribe(): void {
    if (this.timer !== null) this.timers.clearTimeout(this.timer)
    this.timer = null
    const attempt = ++this.attempt
    this.bound = null
    this.buffer = []
    this.lastSeq = 0
    this.staging = null
    this.reads.invalidate()
    if (this.snap.sync !== "starting") this.publish({ sync: "resyncing" })
    this.port.subscribe((e) => this.receive(attempt, e)).then(
      (reply) => this.subscribed(attempt, reply),
      () => this.broken(attempt),
    )
  }

  private subscribed(attempt: number, reply: Reply): void {
    if (attempt !== this.attempt) return
    if (!("ok" in reply)) return this.broken(attempt)
    this.bound = reply.stream
    this.publish({ stream: reply.stream })
    const early = this.buffer
    this.buffer = []
    for (const e of early) if (attempt === this.attempt) this.receive(attempt, e)
  }

  private broken(attempt: number): void {
    if (attempt !== this.attempt || !this.running) return
    this.attempt++
    this.bound = null
    this.failures++
    if (this.failures > this.retryRule.attempts) {
      this.publish({ sync: "broken" })
      return
    }
    const pause = Math.min(this.retryRule.base * 2 ** (this.failures - 1), this.retryRule.max)
    this.timer = this.timers.setTimeout(() => { this.timer = null; this.resubscribe() }, pause)
  }

  private receive(attempt: number, e: Event): void {
    if (attempt !== this.attempt || !this.running) return
    if (this.bound === null) { this.buffer.push(e); return }
    if (e.stream !== this.bound) return
    if (e.seq !== this.lastSeq + 1) return this.resubscribe()
    this.lastSeq = e.seq
    switch (e.type) {
      case "copy":
      case "batch":
        if (this.snap.sync === "stopped") return this.ack(e)
        if (!this.stage(e)) return this.resubscribe()
        return
      case "connection":
        this.publish({ connection: e.state })
        return this.ack(e)
      case "helperChange":
        this.reads.invalidate()
        this.publish({
          sync: "stopped", helperChange: { knownHostId: e.knownHostId, newHostId: e.newHostId, encounter: e.encounter },
          connection: this.snap.connection && { ...this.snap.connection, phase: "offline" },
        })
        return this.ack(e)
      case "reset":
        this.ack(e)
        if (e.reason === "scope") this.clearScope()
        if (e.reason === "epoch") this.publish({ history: new Map(), bodies: new Map(), gone: new Map() })
        return this.resubscribe()
    }
  }

  private ack(e: Event): void {
    const attempt = this.attempt
    this.port.ack({ stream: e.stream, seq: e.seq }).then(
      (reply) => {
        // A stale ack only means the stream moved on; anything else breaks it.
        if ("error" in reply && reply.error !== "stale" && attempt === this.attempt) this.resubscribe()
      },
      () => this.broken(attempt),
    )
  }

  private stage(e: Extract<Event, { type: "copy" | "batch" }>): boolean {
    let st = this.staging
    if (st === null) {
      if (e.part !== 0) return false
      st = this.staging = { type: e.type, next: 0, entries: [], drafts: [], remove: [], grow: [] }
    }
    if (st.type !== e.type || e.part !== st.next) return false
    st.next++
    st.entries.push(...e.entries)
    st.drafts.push(...e.drafts)
    if (e.type === "batch") { st.remove.push(...e.remove); st.grow.push(...e.grow) }
    this.ack(e)
    if (e.last) {
      this.staging = null
      if (e.type === "copy") this.commitCopy(st, e)
      else this.commitBatch(st, e.cursor)
    }
    return true
  }

  // --- Applying

  private commitCopy(st: Staging, e: Extract<Event, { type: "copy" }>): void {
    const same = this.snap.hostId === e.hostId && this.snap.epoch === e.epoch
    const rows = new Map<string, Stored>()
    let incomplete = false
    for (const entry of st.entries) incomplete = put(rows, entry) || incomplete
    const gone = new Map(same ? this.snap.gone : [])
    for (const [k, r] of this.snap.rows) if (same && r.kind === "request" && !rows.has(k)) gone.set(r.id, r)
    const drafts = new Map<string, DraftState>()
    if (same) for (const [c, d] of this.snap.drafts) if (d.unsaved !== null) drafts.set(c, { ...d, saving: false })
    for (const l of st.drafts) drafts.set(l.conversationId, savedDraft(drafts.get(l.conversationId), l))
    // Bodies stay only where the record still has the same revision.
    const bodies = new Map<string, Body>()
    if (same) {
      for (const [id, b] of this.snap.bodies) {
        const m = rows.get(rowKey("message", id))
        if (isMessage(m) && m.rev === b.rev && m.bodyRef !== undefined) bodies.set(id, b)
      }
    }
    this.failures = 0
    this.publish({
      sync: "live", hostId: e.hostId, epoch: e.epoch, cursor: e.cursor, connection: e.state,
      rows, incomplete, gone, drafts, bodies, history: same ? this.snap.history : new Map(),
    })
    this.reads.resume()
  }

  private commitBatch(st: Staging, cursor: string): void {
    const rows = new Map(this.snap.rows)
    const bodies = new Map(this.snap.bodies)
    const gone = new Map(this.snap.gone)
    let incomplete = this.snap.incomplete
    const repairs: { id: string, rev: string }[] = []
    for (const entry of st.entries) {
      incomplete = put(rows, entry) || incomplete
      if (isRow(entry) && entry.kind === "message") {
        const b = bodies.get(entry.id)
        if (b && (b.rev !== entry.rev || entry.bodyRef === undefined)) {
          bodies.delete(entry.id)
          // A record read by reference that the view was showing is read again.
          if (entry.bodyRef !== undefined) repairs.push({ id: entry.id, rev: entry.rev })
        }
      }
    }
    for (const k of st.remove) {
      const key = rowKey(k.kind, k.id)
      const old = rows.get(key)
      if (old?.kind === "request") gone.set(old.id, old as Request)
      rows.delete(key)
      if (k.kind === "message") bodies.delete(k.id)
    }
    for (const g of st.grow) {
      const key = rowKey(g.key.kind, g.key.id)
      const m = rows.get(key)
      if (!isMessage(m) || !growable(m)) continue
      const base = baseText(m, bodies.get(m.id))
      if (base !== null && base.length === g.from) {
        rows.set(key, withText(m, g.rev, base + g.text))
        if (m.bodyRef !== undefined) bodies.set(m.id, { state: "ready", rev: g.rev, text: base + g.text })
      } else {
        // Without the complete base the text waits for a read at the new revision.
        rows.set(key, { ...m, rev: g.rev })
        bodies.set(m.id, { state: "loading", rev: g.rev })
        repairs.push({ id: m.id, rev: g.rev })
      }
    }
    const drafts = new Map(this.snap.drafts)
    for (const l of st.drafts) drafts.set(l.conversationId, savedDraft(drafts.get(l.conversationId), l))
    const history = removeFromHistory(this.snap.history, st.remove)
    this.publish({ rows, bodies, gone, incomplete, drafts, history, cursor })
    for (const r of repairs) this.reads.repair(r.id, r.rev)
  }

  private clearScope(): void {
    this.scope++
    this.reads.invalidate()
    this.publish({
      rows: new Map(), incomplete: false, bodies: new Map(), history: new Map(), drafts: new Map(),
      gone: new Map(), hostId: null, epoch: null, cursor: null,
    })
  }

  private readable(): boolean {
    return this.running && this.bound !== null && this.snap.sync === "live"
  }

  private draftOf(conversationId: string): DraftState {
    return this.snap.drafts.get(conversationId) ?? NO_DRAFT
  }

  private setDraft(conversationId: string, d: DraftState): void {
    const drafts = new Map(this.snap.drafts)
    drafts.set(conversationId, d)
    this.publish({ drafts })
  }

  private publish(patch: Partial<Snapshot>): void {
    this.snap = Object.freeze({ ...this.snap, ...patch })
    for (const l of [...this.listeners]) l()
  }
}

// Stores an entry by key; returns true when an unreadable entry has no key.
function put(rows: Map<string, Stored>, entry: Entry): boolean {
  if (entry.kind !== "unreadable" && isRow(entry)) {
    rows.set(rowKey(entry.kind, entry.id), entry)
    return false
  }
  const key = entry.kind === "unreadable" ? (entry as { key: Key | null }).key : recoverKey(entry)
  if (key === null) return true
  rows.set(rowKey(key.kind, key.id), { kind: "unreadable", key })
  return false
}

function savedDraft(d: DraftState | undefined, saved: Local): DraftState {
  const old = d ?? NO_DRAFT
  const unsaved = old.unsaved === saved.text ? null : old.unsaved
  // Unsaved text keeps the revision it was typed on.
  return { ...old, saved, unsaved, base: unsaved === null ? saved.rev : old.base }
}

function removeFromHistory(history: ReadonlyMap<string, History>, remove: Key[]): ReadonlyMap<string, History> {
  const ids = remove.filter((k) => k.kind === "message").map((k) => k.id)
  if (ids.length === 0) return history
  const out = new Map<string, History>()
  for (const [c, h] of history) {
    if (!ids.some((id) => h.entries.has(id))) { out.set(c, h); continue }
    const entries = new Map(h.entries)
    for (const id of ids) entries.delete(id)
    out.set(c, { ...h, entries })
  }
  return out
}
