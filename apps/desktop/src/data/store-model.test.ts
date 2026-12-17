// Random event orders against a simple model: the native side's own copy.
// Whatever mix of parts, growth, gaps, resets, early events and body repairs
// arrives, once the stream is quiet the window must hold exactly that copy.

import { describe, expect, it } from "vitest";
import type { Message, Row } from "../seam/records";
import type { Grow, Key, Local } from "../seam/types";
import { FakeNative, flush, ManualTimers, type EventBody } from "./fake-native";
import { conv, msg } from "./rows";
import { draft } from "./select";
import { createStore, rowKey } from "./store";

function random(seed: number): (n: number) => number {
  let a = seed >>> 0
  return (n) => {
    a = (a + 0x6d2b79f5) >>> 0
    let t = Math.imul(a ^ (a >>> 15), a | 1)
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61)
    return Math.floor((((t ^ (t >>> 14)) >>> 0) / 4294967296) * n)
  }
}

const ALPHABET = ["a", "b", "Δ", "é", "😀", " "]

async function trial(seed: number): Promise<{ streams: number, repairs: number }> {
  const r = random(seed)
  const native = new FakeNative()
  const timers = new ManualTimers()
  const store = createStore(native, { timers, retry: { base: 10, max: 10, attempts: 1_000 } })
  const world = new Map<string, Row>()
  const drafts = new Map<string, Local>()
  let revs = 0
  const put = (row: Row) => world.set(rowKey(row.kind, row.id), row)
  for (let i = 0; i < 4; i++) put(conv(`c${i}`))
  for (let i = 0; i < 6; i++) put(msg(`m${i}`, String(i + 1), { conversationId: `c${i % 4}` }))

  const text = () => Array.from({ length: 1 + r(4) }, () => ALPHABET[r(ALPHABET.length)]).join("")
  const messages = () => [...world.values()].filter((x): x is Message => x.kind === "message")

  // Sends a fresh copy, split into parts, before or after the reply.
  async function serveSubscribe(): Promise<void> {
    while (native.open("subscribe").length > 0) {
      const rows = [...world.values()]
      const cut = r(rows.length + 1)
      const parts: EventBody[] = [rows.slice(0, cut), rows.slice(cut)].map((entries, part) => ({
        type: "copy", hostId: "h", epoch: "e", cursor: `k${revs}`, part, last: part === 1,
        state: { phase: "following", machine: "m", verifiedAt: null }, entries, drafts: part === 0 ? [...drafts.values()] : [],
      }))
      if (r(2) === 0) {
        native.emit(parts[0]!)
        native.answer("subscribe", { ok: true })
        await flush()
        native.emit(parts[1]!)
      } else {
        native.answer("subscribe", { ok: true })
        await flush()
        for (const p of parts) native.emit(p)
      }
      await flush()
    }
  }

  async function serveBodies(): Promise<void> {
    for (const ask of native.open("body")) {
      if (ask.op !== "body") continue
      const m = world.get(rowKey("message", ask.messageId)) as Message | undefined
      native.answer("body", m && m.rev === ask.rev ? { body: m.body!, rev: m.rev } : { error: "stale" }, ask.stream)
    }
    await flush()
  }

  store.start()
  await serveSubscribe()

  for (let step = 0; step < 40; step++) {
    const entries: Row[] = [], remove: Key[] = [], grow: Grow[] = [], local: Local[] = []
    // The native side sends one final operation per key in a batch.
    const touched = (id: string) =>
      entries.some((e) => e.id === id) || remove.some((k) => k.id === id) || grow.some((g) => g.key.id === id)
    for (let n = 1 + r(3); n > 0; n--) {
      const op = r(10)
      const ms = messages().filter((m) => !touched(m.id))
      if (op < 3) {
        const id = `m${r(10)}`
        if (touched(id)) continue
        const old = world.get(rowKey("message", id)) as Message | undefined
        const row = msg(id, old?.position ?? String(1 + r(2 ** 20)) + "000000000000", { rev: `r${++revs}`, body: text(), conversationId: `c${r(4)}` })
        put(row); entries.push(row)
      } else if (op < 4 && ms.length > 0) {
        const m = ms[r(ms.length)]!
        world.delete(rowKey("message", m.id)); remove.push({ kind: "message", id: m.id })
      } else if (op < 8 && ms.length > 0) {
        const m = ms[r(ms.length)]!
        const t = text()
        const next = { ...m, rev: `r${++revs}`, body: m.body! + t } as Message
        // Now and then the window is told an offset it cannot match.
        const from = r(8) === 0 ? m.body!.length + 1 : m.body!.length
        put(next); grow.push({ key: { kind: "message", id: m.id }, rev: next.rev, from, text: t })
      } else {
        const c = `c${r(4)}`
        const d = { conversationId: c, rev: `d${++revs}`, text: r(3) === 0 ? "" : text() }
        drafts.set(c, d); local.push(d)
      }
    }
    const fault = r(12)
    const parts = 1 + r(3)
    for (let p = 0; p < parts; p++) {
      native.emit({
        type: "batch", cursor: `k${revs}`, part: p, last: p === parts - 1,
        entries: p === 0 ? entries : [], remove: p === parts - 1 ? remove : [], grow: p === parts - 1 ? grow : [],
        drafts: p === 0 ? local : [],
      }, fault === 0 && p === parts - 1 ? { seq: native.seq + 2 } : {})
      if (fault === 1 && p === 0 && parts > 1) { native.emit({ type: "reset", reason: r(2) ? "lag" : "refresh" }); break }
    }
    if (fault === 2) native.emit({ type: "connection", state: { phase: "offline", machine: "m", verifiedAt: null } })
    if (fault === 3) native.emitTo(0, { type: "batch", cursor: "x", part: 0, last: true, entries: [conv("intruder")], remove: [], grow: [], drafts: [] } as EventBody, "w0", 1)
    await flush()
    await serveSubscribe()
    if (r(2) === 0) await serveBodies()
  }
  for (let i = 0; i < 5; i++) { await serveBodies(); await serveSubscribe() }

  const s = store.getSnapshot()
  expect(s.sync).toBe("live")
  const sorted = (m: ReadonlyMap<string, unknown>) => [...m.entries()].sort(([a], [b]) => a.localeCompare(b))
  expect(sorted(s.rows)).toEqual(sorted(world))
  expect([...s.bodies.values()].filter((b) => b.state === "loading")).toEqual([])
  for (const [c, d] of drafts) expect(draft(s, c)).toMatchObject({ text: d.text, saved: d, dirty: false })
  return { streams: native.streams, repairs: native.asks.filter((a) => a.ask.op === "body").length }
}

describe("random event orders", () => {
  it("end with the native side's copy", async () => {
    let streams = 0, repairs = 0
    for (let seed = 1; seed <= 150; seed++) {
      try {
        const t = await trial(seed)
        streams += t.streams; repairs += t.repairs
      } catch (e) { throw new Error(`seed ${seed}: ${(e as Error).message}`) }
    }
    // The trials did take the recovery paths.
    expect(streams).toBeGreaterThan(300)
    expect(repairs).toBeGreaterThan(100)
  })
})
