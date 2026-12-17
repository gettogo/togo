// Reads a window makes: older history pages and message bodies. At most four
// run at once. A reply counts only if nothing it depends on changed since
// the ask: the stream, the message revision or the history selection.

import type { Port } from "../seam/port";
import { isRow, recoverKey, type Message } from "../seam/records";
import type { Entry, Reply } from "../seam/types";
import { byPosition, isMessage, withText } from "./text";
import type { Body, History, Snapshot, Stored } from "./view";

const LIMIT = 4
// After a fresh copy, history is read again as far back as the window had
// it, within these bounds.
const REFETCH_ENTRIES = 1_000
const REFETCH_PAGES = 40
const key = (kind: string, id: string) => `${kind}\u0000${id}`

type Host = {
  snapshot(): Snapshot
  // The bound stream while reads are allowed, else null.
  stream(): string | null
  update(patch: Partial<Snapshot>): void
  broken(): void
  // Whether the live set removed this message since the copy.
  removed(messageId: string): boolean
  setTimeout(fn: () => void, ms: number): unknown
}

// Pause before reading history again after a refusal such as busy, per try.
const AGAIN_MS = 1_000

const FRESH: History = {
  anchor: null, entries: new Map(), next: null, loading: false, refreshing: false, done: false, error: null,
}

export class Reads {
  private gen = 0
  private active = 0
  private queue: ((gen: number) => Promise<void>)[] = []
  // Body reads out now, by message and revision, so none is asked twice.
  private outstanding = new Map<string, string>()
  // Histories whose reading again failed: how far back, and how many tries.
  private again = new Map<string, { wanted: number, tries: number }>()

  constructor(private port: Port, private host: Host) {}

  // Forgets every read in flight; their replies will be dropped.
  invalidate(): void {
    this.gen++
    this.active = 0
    this.queue = []
    this.outstanding.clear()
    this.again.clear()
    const s = this.host.snapshot()
    if ([...s.history.values()].some((h) => h.loading || h.refreshing)) {
      const history = new Map<string, History>()
      for (const [c, h] of s.history) history.set(c, h.loading || h.refreshing ? { ...h, loading: false, refreshing: false } : h)
      this.host.update({ history })
    }
  }

  // After a fresh copy or once following again, asks again for every body
  // still wanted at a revision that still counts.
  resume(): void {
    for (const [c, a] of this.again) {
      if (this.host.snapshot().history.get(c)?.refreshing) this.refetch(c, a.wanted)
    }
    const s = this.host.snapshot()
    for (const [id, b] of s.bodies) {
      if (b.state === "ready" || findMessage(s, id)?.rev !== b.rev) continue
      if (b.state === "failed") this.setBody(id, { state: "loading", rev: b.rev })
      this.fetch(id, b.rev)
    }
  }

  // After a fresh copy from the same host the old continuation tokens are
  // void and removals may have been missed. Each paged history is read
  // again from the start; the old pages stay shown until the new ones are in.
  refresh(): void {
    const history = this.host.snapshot().history
    // A selection without pages, or one that said done, starts over.
    const kept = new Map([...history].filter(([, h]) => h.entries.size > 0))
    if (kept.size !== history.size) this.host.update({ history: kept })
    for (const [c, h] of kept) this.refetch(c, Math.min(h.entries.size, REFETCH_ENTRIES))
  }

  private refetch(conversationId: string, wanted: number): void {
    const stream = this.host.stream()
    if (stream === null) return
    const s = this.host.snapshot()
    const old = s.history.get(conversationId) ?? FRESH
    const anchor = edge(s, conversationId)
    if (anchor === null) {
      // Nothing live to count back from: the old pages cannot be checked.
      this.setHistory(conversationId, FRESH)
      return
    }
    this.setHistory(conversationId, { ...old, loading: false, refreshing: true, error: null })
    const entries = new Map<string, Stored>()
    let page: string | null = null
    let pages = 0
    const step = (): void => this.run(async (gen) => {
      const reply = await this.port.older({ stream, conversationId, before: anchor, ...(page !== null ? { page } : {}) })
      if (gen !== this.gen) return
      const now = this.host.snapshot().history.get(conversationId)
      if (!now?.refreshing) return
      if (!("items" in reply)) {
        // The old pages are unchecked. They stay on screen and are read
        // again: after a pause while following (busy is no disconnect), else
        // once the stream follows. After three failures they are dropped and
        // the next read starts a new selection.
        const tries = (this.again.get(conversationId)?.tries ?? 0) + 1
        if (tries >= 3) {
          this.again.delete(conversationId)
          this.setHistory(conversationId, { ...FRESH, error: errorOf(reply) })
          return
        }
        this.again.set(conversationId, { wanted, tries })
        this.setHistory(conversationId, { ...now, error: errorOf(reply) })
        if (this.host.snapshot().connection?.phase === "following") {
          this.host.setTimeout(() => {
            const a = this.again.get(conversationId)
            if (gen === this.gen && a?.tries === tries && this.host.snapshot().history.get(conversationId)?.refreshing) {
              this.refetch(conversationId, a.wanted)
            }
          }, AGAIN_MS * tries)
        }
        return
      }
      for (const item of reply.items) this.addPage(entries, item, conversationId)
      page = reply.next ?? null
      pages++
      if (page !== null && entries.size < wanted && pages < REFETCH_PAGES) return step()
      // Removals that came while the pages were read win.
      for (const id of [...entries.keys()]) if (this.host.removed(id)) entries.delete(id)
      if (entries.size === 0 && !this.host.snapshot().rows.has(key("message", anchor))) {
        const history = new Map(this.host.snapshot().history)
        history.delete(conversationId)
        this.host.update({ history })
        return
      }
      this.again.delete(conversationId)
      this.setHistory(conversationId, {
        anchor, entries, next: page, done: page === null, loading: false, refreshing: false, error: null,
      })
    })
    step()
  }

  older(conversationId: string): void {
    const stream = this.host.stream()
    if (stream === null) return
    const s = this.host.snapshot()
    const h = s.history.get(conversationId) ?? FRESH
    if (h.loading || h.refreshing || h.done) return
    // The selection stays fixed: the same anchor, then each next as page.
    const anchor = h.anchor ?? edge(s, conversationId)
    if (anchor === null) return
    const page = h.next
    this.setHistory(conversationId, { ...h, anchor, loading: true, error: null })
    this.run(async (gen) => {
      const reply = await this.port.older({ stream, conversationId, before: anchor, ...(page !== null ? { page } : {}) })
      if (gen !== this.gen) return
      const now = this.host.snapshot().history.get(conversationId)
      if (!now || now.anchor !== anchor || !now.loading) return
      const gone = !this.host.snapshot().rows.has(key("message", anchor))
      if ("items" in reply && reply.items.length === 0 && now.entries.size === 0 && gone) {
        // The anchor left before its first page came; start over from the new edge.
        const history = new Map(this.host.snapshot().history)
        history.delete(conversationId)
        this.host.update({ history })
        return
      }
      if ("items" in reply) {
        const entries = new Map(now.entries)
        for (const item of reply.items) this.addPage(entries, item, conversationId)
        this.setHistory(conversationId, {
          ...now, entries, next: reply.next ?? null, done: reply.next === undefined, loading: false,
        })
      } else {
        this.setHistory(conversationId, { ...now, loading: false, error: errorOf(reply) })
      }
    })
  }

  // A body the view shows: by reference, or a failed read asked again.
  body(messageId: string): void {
    if (this.host.stream() === null) return
    const s = this.host.snapshot()
    const m = findMessage(s, messageId)
    if (!m) return
    const b = s.bodies.get(messageId)
    const mine = b !== undefined && b.rev === m.rev
    if (m.bodyRef === undefined && !mine) return
    if ((mine && b.state === "ready") || this.outstanding.get(messageId) === m.rev) return
    this.setBody(messageId, { state: "loading", rev: m.rev })
    this.fetch(messageId, m.rev)
  }

  // The store marked this body loading because growth could not be applied.
  repair(messageId: string, rev: string): void {
    if (this.host.stream() !== null) this.fetch(messageId, rev)
  }

  private fetch(messageId: string, rev: string): void {
    const stream = this.host.stream()
    if (stream === null || this.outstanding.get(messageId) === rev) return
    this.outstanding.set(messageId, rev)
    this.run(async (gen) => {
      let reply: Reply
      try {
        reply = await this.port.body({ stream, messageId, rev })
      } finally {
        if (gen === this.gen && this.outstanding.get(messageId) === rev) this.outstanding.delete(messageId)
      }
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
      } else if (findMessage(s, messageId)?.rev === rev) {
        // The revision still counts, so the failure is shown and can be
        // retried; it is also asked again once the stream follows.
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

  // History keeps messages of this conversation by id. Live rows and live
  // removals win; a damaged entry stays as a placeholder when its identity
  // survived.
  private addPage(entries: Map<string, Stored>, item: Entry, conversationId: string): void {
    const live = this.host.snapshot().rows
    if (item.kind !== "unreadable" && isRow(item)) {
      if (item.kind === "message" && item.conversationId === conversationId && !this.host.removed(item.id)) {
        entries.set(item.id, item)
      }
      return
    }
    const k = item.kind === "unreadable" ? (item as { key: { kind: string, id: string } | null }).key : recoverKey(item)
    if (k?.kind === "message" && !live.has(key(k.kind, k.id)) && !this.host.removed(k.id)) {
      entries.set(k.id, { kind: "unreadable", key: k })
    }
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

// Where history pages back from: the oldest message of the newest unbroken
// run of positions. An old message kept live on its own (an open request, a
// late change) is no anchor; pages may overlap the live set, where live wins.
function edge(s: Snapshot, conversationId: string): string | null {
  const mine: Message[] = []
  for (const r of s.rows.values()) if (isMessage(r) && r.conversationId === conversationId) mine.push(r)
  if (mine.length === 0) return null
  mine.sort(byPosition).reverse()
  let at = mine[0]!
  for (const m of mine.slice(1)) {
    if (BigInt(at.position) - BigInt(m.position) !== 1n) break
    at = m
  }
  return at.id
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
