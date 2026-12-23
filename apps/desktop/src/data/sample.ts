// A fake native side for development and for the views. Deterministic: time
// only moves when step() is called, and every reply and event follows from
// the script below. It keeps the contract's rules: one unacknowledged event
// per stream, events before the subscribe reply, parts, growth and replies.

import type { Port } from "../seam/port";
import type { Change as FileChange, Message, Request, Row } from "../seam/records";
import type { Entry, Event, Grow, Key, Local, State } from "../seam/types";
import { nativeDraft } from "./fake-native";
import { assistant, buildWorld, clock, type Clock, message, type World } from "./sample-content";
import { INVOICE_RESULT, STREAM_TEXT } from "./sample-stories";
import { uploadTail } from "./sample-stories-more";

export type SamplePort = Port & {
  now(): number
  // Moves the clock forward and plays whatever the script holds until then.
  step(ms: number): void
  // Steps on a timer for the development page; returns a stop function.
  autoplay(intervalMs?: number): () => void
  helperChange(): void
  scopeLoss(): void
  // Puts or removes rows at once, for driving a window by hand or from a test.
  put(rows: Row[]): void
  remove(keys: Key[]): void
  // The stream breaks and comes back with the same rows on a new one.
  reconnect(): void
}

type Change = { put?: Row[], remove?: Key[], grow?: Grow[], drafts?: Local[] }
type Beat = { t: number, run: (s: Sample) => void }

const keyOf = (r: Key) => `${r.kind}\u0000${r.id}`
const HOST = "host-sample"
const PART_SIZE = 40

class Sample {
  at: Clock
  world: World
  clock = 0
  stream: string | null = null
  streams = 0
  seq = 0
  cursor = 1
  epoch = "e1"
  // Fresh revisions for drafts that exist only as a conflict reply.
  draftRevs = 100
  listener: ((e: Event) => void) | null = null
  outbox: Event[] = []
  waiting: number | null = null
  online = true
  phase: State["phase"] = "following"
  verifiedAt: string | null
  script: Beat[]

  constructor(script: Beat[], start: number) {
    this.at = clock(start)
    this.world = buildWorld(this.at)
    this.verifiedAt = this.at(0)
    this.script = [...script].sort((a, b) => a.t - b.t)
  }

  // The next free position in a conversation.
  next(conversationId: string): number {
    let max = 0
    for (const r of this.world.rows.values()) {
      if (r.kind === "message" && r.conversationId === conversationId) max = Math.max(max, Number(r.position))
    }
    return max + 1
  }

  say(conversationId: string, id: string, text: string, rest: Partial<Message> = {}): Message {
    const pos = this.next(conversationId)
    return message(this.at, conversationId, id, pos, this.clock, { item: assistant(this.at, `${id}-i`, pos, this.clock, text), ...rest } as never)
  }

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
  const id = "c02-live"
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
      item: { ...m.item!, seq: Number(m.position) + 1, assistant: { text: STREAM_TEXT.trimEnd(), partial: false } } } as Message] })
  } })
  return beats
}

// A run ends: the record says how, and the job is no longer live.
function finish(s: Sample, conversationId: string, phase: "completed" | "failed"): Row[] {
  const run = s.row<Row & { kind: "run" }>("run", `${conversationId}-u1`)!
  const conv = s.row<Row & { kind: "conversation" }>("conversation", conversationId)!
  const { activeRunId: _, ...rest } = conv
  return [
    { ...run, rev: "2", phase, endedAt: s.at(s.clock) },
    { ...rest, rev: String(Number(conv.rev) + 1), updatedAt: s.at(s.clock), actions: ["send"] },
  ]
}

const SCRIPT: Beat[] = [
  ...streamBeats(),
  // The upload tests finish with a long output.
  { t: 3_000, run: (s) => {
    const m = s.row<Message>("message", "c06-run")!
    if (m.item?.kind !== "tool") return
    s.change({ put: [{ ...m, rev: "2", item: { ...m.item, seq: m.item.seq + 1, tool: {
      ...m.item.tool, state: "ok", endedAt: s.at(s.clock), output: uploadTail(), exitCode: 0 } } } as Message] })
  } },
  // Another window saves the same draft, so a save from here conflicts.
  { t: 5_000, run: (s) => s.change({ drafts: [{ conversationId: "c09", rev: "d2", text: "Also list the rollback steps, and who signs off on each." }] }) },
  // The branch question closes with a known result.
  { t: 8_000, run: (s) => {
    const q = s.row<Request>("request", "c07-q1")!
    const said = message(s.at, "c07", "c07-answer", s.next("c07"), s.clock, { author: "user", body: "next" })
    s.change({ put: [{ ...q, rev: "2", state: "answered", outcome: { decision: "answered", choiceId: "next" } }, said] })
    s.change({ put: [s.say("c07", "c07-done", "Committed the notes to next as docs/releases/2.4.md.")] })
  } },
  // The flag question leaves the live set; its result is unknown.
  { t: 10_000, run: (s) => s.change({ remove: [{ kind: "request", id: "c08-q1" }] }) },
  // The connection drops and comes back; the window gets a fresh copy.
  { t: 12_000, run: (s) => {
    s.phase = "offline"
    if (s.stream) s.queue({ stream: s.stream, seq: 0, type: "connection", state: s.state() })
    s.online = false
  } },
  // Work goes on while the window is away; the fresh copy brings it.
  { t: 13_000, run: (s) => s.change({ put: [
    s.say("c05", "c05-found", "Found it: `drain()` resets every counter when the queue looks empty, including jobs still in backoff. It should only reset jobs that finished. Want me to change that?"),
    { ...s.row("conversation", "c05")!, rev: "2", latestMessageId: "c05-found", updatedAt: s.at(13_000) } as Row,
  ] }) },
  { t: 15_000, run: (s) => {
    s.online = true
    s.phase = "following"
    s.verifiedAt = s.at(15_000)
    if (s.stream) s.queue({ stream: s.stream, seq: 0, type: "reset", reason: "lag" })
  } },
  // The invoice question is allowed at the terminal; the tests run and pass.
  { t: 20_000, run: (s) => {
    const q = s.row<Request>("request", "c01-q1")!
    const pos = s.next("c01")
    const tests = message(s.at, "c01", "c01-tests", pos, s.clock, { item: {
      id: "c01-tests-i", seq: pos, at: s.at(s.clock), kind: "tool", tool: {
        callId: "c01-tests-call", name: "bash", title: "Run the billing tests", category: "shell",
        subject: { kind: "command", text: q.action.command! }, state: "running", startedAt: s.at(s.clock), endedAt: null,
      } } })
    s.change({ put: [{ ...q, rev: "2", state: "answered", outcome: { decision: "allowed", choiceId: "allow_once" } }, tests] })
  } },
  { t: 23_000, run: (s) => {
    const m = s.row<Message>("message", "c01-tests")!
    if (m.item?.kind !== "tool") return
    s.change({ put: [{ ...m, rev: "2", item: { ...m.item, seq: m.item.seq + 1, tool: {
      ...m.item.tool, state: "ok", endedAt: s.at(s.clock), output: INVOICE_RESULT, exitCode: 0 } } } as Message] })
  } },
  { t: 24_000, run: (s) => s.change({ put: [
    s.say("c01", "c01-done", "All 64 billing tests pass, including the new rounding cases, and money.ts is fully covered. The PDF and the API now show the same totals for the examples in the report."),
    ...finish(s, "c01", "completed"),
  ] }) },
]

// Not part of the script: a question that arrives in a job while it is
// open, three seconds in, for looking at how it comes in.
export const ARRIVING: Beat[] = [
  { t: 3_000, run: (s) => {
    const r: Request = {
      kind: "request", id: "c05-q1", rev: "1", conversationId: "c05", generation: "g1", runId: "c05-u1",
      question: "Run the queue tests?", action: { kind: "command", target: "atlas", command: "pnpm vitest run src/queue --reporter=dot" },
      choices: [{ id: "allow_once", label: "Allow once" }, { id: "deny", label: "Deny" }], state: "open", responseMode: "live",
    }
    const asks = message(s.at, "c05", "c05-ask", s.next("c05"), s.clock, { body: "Asks to run the queue tests.", requestId: r.id })
    s.change({ put: [r, asks] })
  } },
]

export type SampleOptions = { start?: number, script?: Beat[], extra?: Beat[] }

// start is the wall time the sample begins at; tests pass a fixed one.
export function samplePort(options: SampleOptions = {}): SamplePort {
  const s = new Sample([...(options.script ?? SCRIPT), ...(options.extra ?? [])], options.start ?? Date.now())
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
    async patch({ stream, changeId, rev }) {
      if (!bound(stream)) return { stream, error: "stale" }
      if (!s.online) return { stream, error: "offline" }
      const c = s.row<FileChange>("change", changeId)
      const text = s.world.patches.get(changeId)
      return !c || c.rev !== rev || text === undefined ? { stream, error: "stale" } : { stream, body: text, rev }
    },
    async draft(ask) {
      const { stream } = ask
      if (!bound(stream)) return { stream, error: "stale" }
      if (ask.text.length > 64 * 1024) return { stream, error: "limit" }
      // The native rules: a stale base is a conflict naming the current
      // version, and an aside is kept beside the text it lost to.
      const answer = nativeDraft(s.world.drafts, ask, () => `d${++s.draftRevs}`)
      if ("saved" in answer) s.change({ drafts: [answer.saved] })
      return { stream, ...answer }
    },
    // The helper's rules as the sample needs them: one answer for an open
    // request at the revision shown, then the record says how it ended.
    async answer({ stream, requestId, requestRev, choiceId }) {
      if (!bound(stream)) return { stream, error: "stale" }
      if (!s.online) return { stream, error: "offline" }
      const r = s.row<Request>("request", requestId)
      const choice = r?.choices?.find((c) => c.id === choiceId)
      if (!r || r.state !== "open" || r.rev !== requestRev || !choiceId || !choice || choice.acceptsText) return { stream, error: "closed" }
      const decision = r.action.command === undefined ? "answered" : choiceId === "deny" ? "denied" : "allowed"
      const commandId = `sample-${requestId}-${requestRev}`
      s.change({ put: [{ ...r, rev: `${requestRev}a`, state: "answered", commandId, outcome: { decision, choiceId } }] })
      return { stream, receipt: { kind: "receipt", id: commandId, rev: "1", state: "applied", conversationId: r.conversationId, requestId } }
    },
    now: () => s.clock,
    step: (ms) => s.play(s.clock + ms),
    autoplay(intervalMs = 100) {
      const timer = setInterval(() => s.play(s.clock + intervalMs), intervalMs)
      return () => clearInterval(timer)
    },
    helperChange() {
      if (s.stream) s.queue({ stream: s.stream, seq: 0, type: "helperChange", knownHostId: HOST, newHostId: "host-other", encounter: s.at(s.clock) })
    },
    scopeLoss() {
      if (s.stream) s.queue({ stream: s.stream, seq: 0, type: "reset", reason: "scope" })
    },
    put: (rows) => s.change({ put: rows }),
    remove: (keys) => s.change({ remove: keys }),
    reconnect() {
      if (s.stream) s.queue({ stream: s.stream, seq: 0, type: "reset", reason: "lag" })
    },
  }
  return port
}
