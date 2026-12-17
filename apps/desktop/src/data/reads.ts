// Reads a window makes: older history pages and message bodies. At most four
// run at once. A reply counts only if nothing it depends on changed since
// the ask: the stream, the message revision or the history selection.

import type { Port } from "../seam/port";
import { isRow, recoverKey, type Message } from "../seam/records";
import type { Entry, Reply } from "../seam/types";
import { byPosition, isMessage, withText } from "./text";
import type { Body, History, Snapshot, Stored } from "./view";

const LIMIT = 4
const key = (kind: string, id: string) => `${kind}\u0000${id}`

type Host = {
  snapshot(): Snapshot
  // The bound stream while reads are allowed, else null.
  stream(): string | null
  update(patch: Partial<Snapshot>): void
  broken(): void
}

const FRESH: History = { anchor: null, entries: new Map(), next: null, loading: false, done: false, error: null }

export class Reads {
  private gen = 0
  private active = 0
  private queue: ((gen: number) => Promise<void>)[] = []

  constructor(private port: Port, private host: Host) {}

  // Forgets every read in flight; their replies will be dropped.
  invalidate(): void {
    this.gen++
    this.active = 0
    this.queue = []
    const s = this.host.snapshot()
    if ([...s.history.values()].some((h) => h.loading)) {
      const history = new Map<string, History>()
      for (const [c, h] of s.history) history.set(c, h.loading ? { ...h, loading: false } : h)
      this.host.update({ history })
    }
  }

  // After a fresh copy, asks again for bodies still wanted.
  resume(): void {
    for (const [id, b] of this.host.snapshot().bodies) if (b.state === "loading") this.fetch(id, b.rev)
  }

  older(conversationId: string): void {
    const stream = this.host.stream()
    if (stream === null) return
    const s = this.host.snapshot()
    const h = s.history.get(conversationId) ?? FRESH
    if (h.loading || h.done) return
    // The selection stays fixed: the same anchor, then each next as page.
    const anchor = h.anchor ?? earliest(s, conversationId)
    if (anchor === null) return
    const page = h.next
    this.setHistory(conversationId, { ...h, anchor, loading: true, error: null })
    this.run(async (gen) => {
      const reply = await this.port.older({ stream, conversationId, before: anchor, ...(page !== null ? { page } : {}) })
      if (gen !== this.gen) return
      const now = this.host.snapshot().history.get(conversationId)
      if (!now || now.anchor !== anchor || !now.loading) return
      if ("items" in reply) {
        const entries = new Map(now.entries)
        const live = this.host.snapshot().rows
        for (const item of reply.items) addPage(entries, item, conversationId, live)
        this.setHistory(conversationId, {
          ...now, entries, next: reply.next ?? null, done: reply.next === undefined, loading: false,
        })
      } else {
        this.setHistory(conversationId, { ...now, loading: false, error: errorOf(reply) })
      }
    })
  }

  // A body by reference, for a message the view shows.
  body(messageId: string): void {
    if (this.host.stream() === null) return
    const s = this.host.snapshot()
    const m = findMessage(s, messageId)
    if (!m || m.bodyRef === undefined) return
    const b = s.bodies.get(messageId)
    if (b && b.rev === m.rev && b.state !== "failed") return
    this.setBody(messageId, { state: "loading", rev: m.rev })
    this.fetch(messageId, m.rev)
  }

  // The store marked this body loading because growth could not be applied.
  repair(messageId: string, rev: string): void {
    if (this.host.stream() !== null) this.fetch(messageId, rev)
  }

  private fetch(messageId: string, rev: string): void {
    const stream = this.host.stream()
    if (stream === null) return
    this.run(async (gen) => {
      const reply = await this.port.body({ stream, messageId, rev })
      if (gen !== this.gen) return
      const s = this.host.snapshot()
      const b = s.bodies.get(messageId)
      if (!b || b.rev !== rev || b.state !== "loading") return
      if ("body" in reply) {
        // A body at another revision than asked for is discarded.
        if (reply.rev !== rev) return
        const m = s.rows.get(key("message", messageId))
        if (isMessage(m) && m.rev === rev && m.bodyRef === undefined) {
          const rows = new Map(s.rows)
          rows.set(key("message", messageId), withText(m, rev, reply.body))
          const bodies = new Map(s.bodies)
          bodies.delete(messageId)
          this.host.update({ rows, bodies })
        } else if (findMessage(s, messageId)?.rev === rev) {
          this.setBody(messageId, { state: "ready", rev, text: reply.body })
        }
      } else if ("error" in reply && reply.error !== "stale") {
        // Stale means newer data is on its way; anything else is shown.
        this.setBody(messageId, { state: "failed", rev, error: errorOf(reply) })
      }
    })
  }

  private run(task: (gen: number) => Promise<void>): void {
    this.queue.push(task)
    this.pump()
  }

  private pump(): void {
    while (this.active < LIMIT && this.queue.length > 0) {
      const task = this.queue.shift()!
      const gen = this.gen
      this.active++
      task(gen).then(
        () => this.done(gen),
        () => { this.done(gen); if (gen === this.gen) this.host.broken() },
      )
    }
  }

  private done(gen: number): void {
    if (gen !== this.gen) return
    this.active--
    this.pump()
  }

  private setHistory(conversationId: string, h: History): void {
    const history = new Map(this.host.snapshot().history)
    history.set(conversationId, h)
    this.host.update({ history })
  }

  private setBody(messageId: string, b: Body): void {
    const bodies = new Map(this.host.snapshot().bodies)
    bodies.set(messageId, b)
    this.host.update({ bodies })
  }
}

function errorOf(reply: Reply): string {
  return "error" in reply ? reply.error : "unexpected"
}

function earliest(s: Snapshot, conversationId: string): string | null {
  let first: Message | null = null
  const consider = (r: Stored) => {
    if (isMessage(r) && r.conversationId === conversationId && (first === null || byPosition(r, first) < 0)) first = r
  }
  for (const r of s.rows.values()) consider(r)
  return (first as Message | null)?.id ?? null
}

export function findMessage(s: Snapshot, id: string): Message | null {
  const live = s.rows.get(key("message", id))
  if (isMessage(live)) return live
  for (const h of s.history.values()) {
    const m = h.entries.get(id)
    if (isMessage(m)) return m
  }
  return null
}

// History keeps messages of this conversation by id; a damaged entry stays as
// a placeholder when its identity survived.
function addPage(entries: Map<string, Stored>, item: Entry, conversationId: string, live: ReadonlyMap<string, Stored>): void {
  if (item.kind !== "unreadable" && isRow(item)) {
    if (item.kind === "message" && item.conversationId === conversationId) entries.set(item.id, item)
    return
  }
  const k = item.kind === "unreadable" ? (item as { key: { kind: string, id: string } | null }).key : recoverKey(item)
  if (k?.kind === "message" && !live.has(key(k.kind, k.id))) entries.set(k.id, { kind: "unreadable", key: k })
}
