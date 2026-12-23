import type { Answer } from "../seam/types";
// The window's copy of the workspace. Takes the native side's events, keeps
// the live set, history pages, bodies and drafts, and publishes immutable
// snapshots. Plain TypeScript; the views read it through selectors.

import type { Port } from "../seam/port";
import { isRow, type Request } from "../seam/records";
import type { Entry, Event, Grow, Key, Local, Reply } from "../seam/types";
import { put, removeFromHistory, savedDraft } from "./apply";
import { Drafts } from "./drafts";
import { Answers } from "./answers";
import { Patches } from "./patches";
import { Reads } from "./reads";
import { baseText, growable, isMessage, withText } from "./text";
import type { Body, DraftState, Snapshot, Stored } from "./view";

export type Timers = {
  setTimeout(fn: () => void, ms: number): unknown
  clearTimeout(id: unknown): void
}
export type StoreOptions = {
  timers?: Timers
  // Pause before subscribing again after the bridge failed: doubles from base
  // up to max; after `attempts` retries fail in a row the store waits for retry().
  retry?: { base: number, max: number, attempts: number }
  // How long after the last key a draft is saved.
  saveAfterMs?: number
}

export interface Store {
  getSnapshot(): Snapshot
  subscribe(listener: () => void): () => void
  start(): void
  stop(): void
  retry(): void
  loadOlder(conversationId: string): void
  loadBody(messageId: string): void
  // The changed lines of a change the view shows; read once per revision.
  loadPatch(changeId: string): void
  editDraft(conversationId: string, text: string): void
  saveDraft(conversationId: string): Promise<void>
  // Keep mine: writes mine over the pair a conflict shows, without aside.
  keepDraft(conversationId: string): Promise<void>
  // Use the other: writes the other text over the pair, without aside.
  // Without a conflict it drops what was typed here.
  discardDraft(conversationId: string): Promise<void>
  // Drops a third text, after it was copied or the press confirmed, and
  // shows the saved versions. Writes nothing.
  showSavedDrafts(conversationId: string): void
  // Closing: stops editing and saves every draft; resolves within two
  // seconds with the conversations whose text could not be saved.
  flushDrafts(): Promise<string[]>
  // Closing was called off: editing returns.
  cancelClosing(): void
  // One answer to an open request, as this window shows it now.
  // The press names the stream and the revision that were on screen.
  answer(shown: { stream: string | null, requestId: string, rev: string }, choiceId: string | Answer): Promise<void>
}

export const rowKey = (kind: string, id: string): string => `${kind}\u0000${id}`

type Staging = {
  type: "copy" | "batch", next: number,
  entries: Entry[], drafts: Local[], remove: Key[], grow: Grow[],
}

const EMPTY: Snapshot = Object.freeze({
  sync: "starting", connection: null, stream: null, hostId: null, epoch: null, cursor: null,
  rows: new Map(), incomplete: false, bodies: new Map(), history: new Map(), drafts: new Map(),
  gone: new Map(), helperChange: null, closing: false, answers: new Map(), answering: true, patches: new Map(),
})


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
  private drafts: Drafts
  private answers: Answers
  private patches: Patches
  // Set when the scope was cleared: drafts typed since belong to the next copy.
  private cleared = false
  // Messages the live set removed since the last copy; history never brings
  // them back.
  private removed = new Set<string>()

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
      removed: (id) => this.removed.has(id),
      setTimeout: (fn, ms) => this.timers.setTimeout(fn, ms),
    })
    this.drafts = new Drafts(port, {
      snapshot: () => this.snap,
      update: (patch) => this.publish(patch),
      stream: () => this.draftable() ? this.bound : null,
      fence: () => ({ attempt: this.attempt, scope: this.scope }),
      broken: (attempt) => this.broken(attempt),
      setTimeout: (fn, ms) => this.timers.setTimeout(fn, ms),
      clearTimeout: (id) => this.timers.clearTimeout(id),
    }, options.saveAfterMs ?? 600)
    this.answers = new Answers(port, {
      snapshot: () => this.snap,
      update: (patch) => this.publish(patch),
      stream: () => this.readable() ? this.bound : null,
    })
    this.patches = new Patches(port, {
      snapshot: () => this.snap,
      update: (patch) => this.publish(patch),
      stream: () => this.readable() ? this.bound : null,
      setTimeout: (fn, ms) => this.timers.setTimeout(fn, ms),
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
  loadPatch(changeId: string): void { this.patches.load(changeId) }

  editDraft(conversationId: string, text: string): void { this.drafts.edit(conversationId, text) }
  discardDraft(conversationId: string): Promise<void> { return this.drafts.discard(conversationId) }
  showSavedDrafts(conversationId: string): void { this.drafts.showSaved(conversationId) }
  saveDraft(conversationId: string): Promise<void> { return this.drafts.save(conversationId) }
  keepDraft(conversationId: string): Promise<void> { return this.drafts.keep(conversationId) }
  flushDrafts(): Promise<string[]> { return this.drafts.flush() }
  cancelClosing(): void { this.drafts.reopen() }
  answer(shown: { stream: string | null, requestId: string, rev: string }, choiceId: string | Answer): Promise<void> { return this.answers.send(shown, choiceId) }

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
        // Following again without a copy: reads lost meanwhile go out again.
        if (e.state.phase === "following" && this.snap.sync === "live") { this.reads.resume(); this.patches.resume(true) }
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
        // Another scope or another store history: nothing old may stay or mix in.
        if (e.reason === "scope" || e.reason === "epoch") this.clearScope()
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
    if (!same) this.patches.clear()
    const rows = new Map<string, Stored>()
    let incomplete = false
    for (const entry of st.entries) incomplete = put(rows, entry) || incomplete
    const gone = new Map(same ? this.snap.gone : [])
    for (const [k, r] of this.snap.rows) if (same && r.kind === "request" && !rows.has(k)) gone.set(r.id, r)
    // Text typed here survives a copy of the same scope, and one typed after
    // a clear belongs to this copy. The copy's versions are the saved ones.
    const drafts = new Map<string, DraftState>()
    if (same || this.cleared) {
      for (const [c, d] of this.snap.drafts) if (d.unsaved !== null) drafts.set(c, { ...d, saved: null, saving: false })
    }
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
    this.removed = new Set()
    // The known host is back after a helper change, or this is a new copy.
    this.publish({
      sync: "live", hostId: e.hostId, epoch: e.epoch, cursor: e.cursor, connection: e.state, helperChange: null,
      rows, incomplete, gone, drafts, bodies, history: same ? this.snap.history : new Map(),
      // The same id and revision on another host or epoch is another change.
      ...(same ? {} : { patches: new Map() }),
    })
    this.cleared = false
    this.reads.resume()
    this.patches.resume(true)
    if (same) this.reads.refresh()
    this.drafts.onCopy()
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
      if (k.kind === "message") { bodies.delete(k.id); this.removed.add(k.id) }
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
    this.patches.resume(false)
    this.drafts.onVersions(st.drafts.map((l) => l.conversationId))
  }

  private clearScope(): void {
    this.scope++
    this.cleared = true
    this.reads.invalidate()
    this.drafts.clear()
    this.publish({
      rows: new Map(), incomplete: false, bodies: new Map(), history: new Map(), drafts: new Map(),
      gone: new Map(), hostId: null, epoch: null, cursor: null,
    })
  }

  // Drafts are written to this computer's copy of the known helper, so they
  // also go out after a helper change; never while a fresh copy is coming.
  private draftable(): boolean {
    return this.running && this.bound !== null && (this.snap.sync === "live" || this.snap.sync === "stopped")
  }

  private readable(): boolean {
    return this.running && this.bound !== null && this.snap.sync === "live"
  }

  private publish(patch: Partial<Snapshot>): void {
    // An answer's entry ends with the record it was given to, and so do a change's lines.
    if (patch.rows && !patch.answers) patch = { ...patch, answers: this.answers.prune(patch.rows, this.snap.answers) }
    if (patch.rows && !patch.patches) patch = { ...patch, patches: this.patches.prune(patch.rows, this.snap.patches) }
    this.snap = Object.freeze({ ...this.snap, ...patch })
    for (const l of [...this.listeners]) l()
  }
}
