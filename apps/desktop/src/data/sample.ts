// A fake native side for development and for the views. Deterministic: time
// only moves when step() is called, and every reply and event follows from
// the script below. It keeps the contract's rules: one unacknowledged event
// per stream, events before the subscribe reply, parts, growth and replies.

import type { Port } from "../seam/port";
import type { Message, Request, Row } from "../seam/records";
import type { Entry, Event, Grow, Key, Local, State } from "../seam/types";
import { assistant, at, buildWorld, LONG_OUTPUT, message, STREAM_TEXT, type World } from "./sample-content";

export type SamplePort = Port & {
  now(): number
  // Moves the clock forward and plays whatever the script holds until then.
  step(ms: number): void
  // Steps on a timer for the development page; returns a stop function.
  autoplay(intervalMs?: number): () => void
  helperChange(): void
  scopeLoss(): void
}

type Change = { put?: Row[], remove?: Key[], grow?: Grow[], drafts?: Local[] }
type Beat = { t: number, run: (s: Sample) => void }

const keyOf = (r: Key) => `${r.kind}\u0000${r.id}`
const HOST = "host-sample"
const PART_SIZE = 40

class Sample {
  world: World = buildWorld()
  clock = 0
  stream: string | null = null
  streams = 0
  seq = 0
  cursor = 1
  epoch = "e1"
  listener: ((e: Event) => void) | null = null
  outbox: Event[] = []
  waiting: number | null = null
  online = true
  phase: State["phase"] = "following"
  verifiedAt: string | null = at(0)
  script: Beat[]

  constructor(script: Beat[]) { this.script = [...script].sort((a, b) => a.t - b.t) }

  state(): State {
    return { phase: this.phase, machine: "Sample machine", verifiedAt: this.verifiedAt }
  }

  row<T extends Row>(kind: T["kind"], id: string): T | undefined {
    return this.world.rows.get(keyOf({ kind, id })) as T | undefined
  }

  // Applies a change to the native copy and, when following, sends it.
  change(c: Change) {
    for (const r of c.put ?? []) this.world.rows.set(keyOf(r), r)
    for (const k of c.remove ?? []) this.world.rows.delete(keyOf(k))
    for (const g of c.grow ?? []) this.applyGrow(g)
    for (const d of c.drafts ?? []) this.world.drafts.set(d.conversationId, d)
    if (!this.stream || !this.online) return
    if (c.put || c.remove || c.grow) this.cursor++
    this.queue({
      stream: this.stream, seq: 0, type: "batch", cursor: `k${this.cursor}`, part: 0, last: true,
      entries: c.put ?? [], drafts: c.drafts ?? [], remove: c.remove ?? [], grow: c.grow ?? [],
    })
  }

  applyGrow(g: Grow) {
    const m = this.row<Message>("message", g.key.id)
    if (!m) return
    const next = { ...m, rev: g.rev } as Message
    if (m.item?.kind === "assistant") {
      next.item = { ...m.item, assistant: { ...m.item.assistant, text: m.item.assistant.text + g.text } }
    } else if (m.body !== undefined) {
      next.body = m.body + g.text
    }
    this.world.rows.set(keyOf(m), next)
  }

  queue(e: Event) {
    this.outbox.push(e)
    this.pump()
  }

  pump() {
    if (this.waiting !== null || !this.listener || !this.stream) return
    const e = this.outbox.shift()
    if (!e) return
    e.seq = ++this.seq
    this.waiting = e.seq
    this.listener(e)
  }

  copy(): Event[] {
    const stream = this.stream!
    const rows = [...this.world.rows.values()] as Entry[]
    const drafts = [...this.world.drafts.values()]
    const parts: Event[] = []
    for (let i = 0, n = 0; i < Math.max(rows.length, 1); i += PART_SIZE, n++) {
      parts.push({
        stream, seq: 0, type: "copy", hostId: HOST, epoch: this.epoch, cursor: `k${this.cursor}`,
        state: this.state(), part: n, last: i + PART_SIZE >= rows.length,
        entries: rows.slice(i, i + PART_SIZE), drafts: n === 0 ? drafts : [],
      })
    }
    return parts
  }

  play(until: number) {
    while (this.script.length && this.script[0]!.t <= until) {
      const beat = this.script.shift()!
      this.clock = beat.t
      beat.run(this)
    }
    this.clock = until
  }
}

// The streaming job grows in small pieces, as a helper coalesces partial text.
function streamBeats(): Beat[] {
  const beats: Beat[] = []
  const id = "c02-m3"
  const pieces = STREAM_TEXT.match(/.{1,24}/gs) ?? []
  let length = 0
  pieces.forEach((piece, i) => {
    const from = length
    length += piece.length
    beats.push({ t: 500 + i * 250, run: (s) => {
      const m = s.row<Message>("message", id)
      if (!m) return
      s.change({ grow: [{ key: { kind: "message", id }, rev: String(Number(m.rev) + 1), from, text: piece }] })
    } })
  })
  beats.push({ t: 500 + pieces.length * 250 + 250, run: (s) => {
    const m = s.row<Message>("message", id)!
    s.change({ put: [{ ...m, rev: String(Number(m.rev) + 1), state: "complete",
      item: assistant("c02-i3", 4, 40_000, STREAM_TEXT.trimEnd()) } as Message] })
  } })
  return beats
}

const SCRIPT: Beat[] = [
  ...streamBeats(),
  // The tool finishes with a long output.
  { t: 3_000, run: (s) => {
    const m = s.row<Message>("message", "c06-m3")!
    if (m.item?.kind !== "tool") return
    s.change({ put: [{ ...m, rev: "2", item: { ...m.item, seq: 4, tool: { ...m.item.tool, state: "ok", endedAt: at(3_000), output: LONG_OUTPUT, exitCode: 0 } } } as Message] })
  } },
  // Another window saves the same draft, so a save from here conflicts.
  { t: 5_000, run: (s) => s.change({ drafts: [{ conversationId: "c09", rev: "d2", text: "Also list the rollback steps, and who signs off on each." }] }) },
  // A question closes with a known result.
  { t: 8_000, run: (s) => {
    const q = s.row<Request>("request", "c07-q1")!
    s.change({ put: [
      { ...q, rev: "2", state: "answered", outcome: { decision: "answered", choiceId: "next" } },
      message("c07", 4, 8_000, { author: "user", body: "next", runId: "c07-u1" }),
    ] })
  } },
  // Another closes and leaves the live set; its result is unknown.
  { t: 10_000, run: (s) => s.change({ remove: [{ kind: "request", id: "c08-q1" }] }) },
  // The connection drops and comes back; the window gets a fresh copy.
  { t: 12_000, run: (s) => {
    s.phase = "offline"
    if (s.stream) s.queue({ stream: s.stream, seq: 0, type: "connection", state: s.state() })
    s.online = false
  } },
  // Work goes on while the window is away; the fresh copy brings it.
  { t: 13_000, run: (s) => s.change({ put: [
    message("c05", 125, 13_000, { item: assistant("c05-a125", 125, 13_000, "Found it: the counter resets when the queue is drained.") }),
    { ...s.row("conversation", "c05")!, rev: "2", latestMessageId: "c05-m125", updatedAt: at(13_000) } as Row,
  ] }) },
  { t: 15_000, run: (s) => {
    s.online = true
    s.phase = "following"
    s.verifiedAt = at(15_000)
    if (s.stream) s.queue({ stream: s.stream, seq: 0, type: "reset", reason: "lag" })
  } },
]

export function samplePort(script: Beat[] = SCRIPT): SamplePort {
  const s = new Sample(script)
  const bound = (stream: string) => stream === s.stream

  const port: SamplePort = {
    async subscribe(listener) {
      const stream = `w${++s.streams}`
      s.stream = stream
      s.listener = listener
      s.outbox = []
      s.waiting = null
      s.seq = 0
      // The state can come before the copy, and before this reply.
      s.queue({ stream, seq: 0, type: "connection", state: s.state() })
      if (s.online) for (const e of s.copy()) s.queue(e)
      return { stream, ok: true }
    },
    async ack({ stream, seq }) {
      if (!bound(stream)) return { stream, error: "stale" }
      if (seq === s.waiting) {
        s.waiting = null
        queueMicrotask(() => s.pump())
      }
      return { stream, ok: true }
    },
    async older({ stream, conversationId, before, page }) {
      if (!bound(stream)) return { stream, error: "stale" }
      if (!s.online) return { stream, error: "offline" }
      const archive = s.world.archive.get(conversationId) ?? []
      const anchor = s.row<Message>("message", before) ?? archive.find((m) => m.id === before)
      if (!anchor) return { stream, items: [] }
      const older = archive.filter((m) => BigInt(m.position) < BigInt(anchor.position))
      const end = page ? Number(page) : older.length
      const start = Math.max(0, end - 25)
      return { stream, items: older.slice(start, end), ...(start > 0 ? { next: String(start) } : {}) }
    },
    async body({ stream, messageId, rev }) {
      if (!bound(stream)) return { stream, error: "stale" }
      const m = s.row<Message>("message", messageId)
      if (!m || m.rev !== rev) return { stream, error: "stale" }
      const text = m.body ?? (m.item?.kind === "assistant" ? m.item.assistant.text : s.world.bodies.get(messageId))
      return text === undefined ? { stream, error: "stale" } : { stream, body: text, rev }
    },
    async draft({ stream, conversationId, base, text }) {
      if (!bound(stream)) return { stream, error: "stale" }
      if (text.length > 64 * 1024) return { stream, error: "limit" }
      const current = s.world.drafts.get(conversationId) ?? null
      if ((current?.rev ?? null) !== base) {
        return current ? { stream, error: "conflict", current } : { stream, error: "stale" }
      }
      const n = Number((current?.rev ?? "d0").slice(1)) + 1
      const saved: Local = { conversationId, rev: `d${n}`, text }
      s.change({ drafts: [saved] })
      return { stream, saved }
    },
    now: () => s.clock,
    step: (ms) => s.play(s.clock + ms),
    autoplay(intervalMs = 100) {
      const timer = setInterval(() => s.play(s.clock + intervalMs), intervalMs)
      return () => clearInterval(timer)
    },
    helperChange() {
      if (s.stream) s.queue({ stream: s.stream, seq: 0, type: "helperChange", knownHostId: HOST, newHostId: "host-other", encounter: at(s.clock) })
    },
    scopeLoss() {
      if (s.stream) s.queue({ stream: s.stream, seq: 0, type: "reset", reason: "scope" })
    },
  }
  return port
}
