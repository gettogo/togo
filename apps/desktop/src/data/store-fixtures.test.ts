// The stream examples in protocol/v1/workspace/fixtures, as the native side
// would pass them to a window: puts become entries, appends become growth
// with the UTF-8 offset turned into a UTF-16 length.

import { beforeEach, describe, expect, it } from "vitest";
import type { Message } from "../seam/records";
import type { Grow, Key } from "../seam/types";
import { FakeNative, flush, ManualTimers } from "./fake-native";
import { jobs, line, question } from "./select";
import { createStore, rowKey, type Store } from "./store";

type Frame = { method?: string, params?: Record<string, unknown>, result?: Record<string, unknown> }
const fixtures = import.meta.glob<{ frames: Frame[] }>(
  "../../../../protocol/v1/workspace/fixtures/*.json", { eager: true, import: "default" })
const frames = (n: string) => Object.entries(fixtures).find(([f]) => f.endsWith(`/${n}.json`))![1].frames

type Append = { id: string, rev: string, offset: number, text: string }

// UTF-16 length of the first `bytes` UTF-8 bytes of text.
function utf16(text: string, bytes: number): number {
  let b = 0, i = 0
  for (const ch of text) {
    if (b >= bytes) break
    b += new TextEncoder().encode(ch).length
    i += ch.length
  }
  return i
}

let native: FakeNative
let store: Store
// What the native side holds after the frames so far, to convert offsets.
let held: Map<string, string>

const textOf = (m: Message): string =>
  m.body ?? (m.item?.kind === "assistant" ? m.item.assistant.text : m.item?.kind === "thinking" ? m.item.thinking.text : "")

function play(frame: Frame): void {
  if (frame.method !== "workspace.event" || !frame.params || !("cursor" in frame.params)) return
  const p = frame.params as { cursor: string, put: Message[], remove: Key[], append?: Append[] }
  const grow: Grow[] = (p.append ?? []).map((a) => {
    const before = held.get(a.id) ?? ""
    held.set(a.id, before + a.text)
    return { key: { kind: "message", id: a.id }, rev: a.rev, from: utf16(before, a.offset), text: a.text }
  })
  for (const r of p.put) if (r.kind === "message") held.set(r.id, textOf(r))
  native.emit({
    type: "batch", cursor: p.cursor, part: 0, last: true, entries: p.put, drafts: [],
    remove: p.remove.map((k) => ({ kind: k.kind, id: k.id })), grow,
  })
}

async function open(entries: unknown[] = []) {
  store.start()
  native.answer("subscribe", { ok: true })
  await flush()
  native.emit({ type: "copy", hostId: "h", epoch: "e", cursor: "k0", state: { phase: "following", machine: "m", verifiedAt: null }, part: 0, last: true, entries, drafts: [] } as never)
}

const row = (id: string) => store.getSnapshot().rows.get(rowKey("message", id)) as Message

beforeEach(() => {
  native = new FakeNative()
  store = createStore(native, { timers: new ManualTimers() })
  held = new Map()
})

describe("fixture streams", () => {
  it("22: appends after a two-byte character, then takes the full record", async () => {
    await open()
    const [put, a1, a2, full] = frames("22-append")
    play(put!); play(a1!)
    expect(row("rich13").item).toMatchObject({ assistant: { text: "Δa" } })
    expect(row("rich13").rev).toBe("2")
    play(a2!)
    expect(row("rich13").item).toMatchObject({ assistant: { text: "Δabc" } })
    expect(native.open("body")).toEqual([])
    play(full!)
    expect(row("rich13")).toMatchObject({ rev: "4", state: "complete" })
  })

  it("23: a window without the earlier tail asks for the body and takes the full record", async () => {
    await open()
    const [put] = frames("22-append")
    play(put!)
    held.set("rich13", "Δa") // the native side has a tail this window missed
    play(frames("23-refresh")[0]!)
    expect(native.open("body")).toEqual([{ op: "body", stream: "w1", messageId: "rich13", rev: "3" }])
    expect(line(store.getSnapshot(), "c2").entries[0]).toMatchObject({ text: { state: "loading" } })
    // The read returns a newer revision than asked for; it is not used.
    const full = frames("23-refresh")[2]!.result!.items as Message[]
    native.answer("body", { body: "Δabc", rev: full[0]!.rev })
    await flush()
    expect(row("rich13").item).toMatchObject({ assistant: { text: "Δ" } })
    native.emit({ type: "batch", cursor: "p84", part: 0, last: true, entries: full, drafts: [], remove: [], grow: [] })
    expect(row("rich13")).toMatchObject({ rev: "4", item: { assistant: { text: "Δabc" } } })
    expect(store.getSnapshot().bodies.size).toBe(0)
  })

  it("27: a partial history names the last message, loading does not", async () => {
    await open()
    const f = frames("27-history-partial")
    play(f[0]!)
    expect(line(store.getSnapshot(), "c8").current).toBeNull()
    play(f[1]!)
    expect(line(store.getSnapshot(), "c8").current).toBe("m8")
    play(f[2]!)
    expect(line(store.getSnapshot(), "c8").current).toBeNull()
  })

  it("28: closed questions keep a result only when the record names one", async () => {
    await open([{ kind: "conversation", id: "c1", rev: "1", projectId: "p", updatedAt: "2026-12-16T10:00:00Z", title: "t", agent: "pi", route: "terminal", generation: "g1", availability: "online", actions: [] }])
    for (const f of frames("28-answer-settled")) play(f)
    const s = store.getSnapshot()
    expect(question(s, "q1")).toMatchObject({ phase: "closed", outcome: { decision: "allowed", choiceId: "allow_once" }, receipt: { state: "applied" } })
    expect(question(s, "q2")!.outcome).toEqual({ decision: "denied", choiceId: "deny" })
    expect(question(s, "q3")!.outcome).toEqual({ decision: "answered" })
    expect(question(s, "q4")).toMatchObject({ phase: "closed", outcome: null, receipt: { reason: "closed_unknown" } })
    expect(jobs(s)[0]!.jobs[0]!.needsYou).toBe(false)
  })
})
