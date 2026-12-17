import { describe, expect, it } from "vitest";
import { isRow, type Conversation } from "../seam/records";
import type { Event } from "../seam/types";
import { samplePort } from "./sample";

// Collects what the sample sends, acknowledging each event as a window would.
async function drain(port = samplePort()) {
  const events: Event[] = []
  const reply = await port.subscribe((e) => {
    events.push(e)
    queueMicrotask(() => void port.ack({ stream: e.stream, seq: e.seq }))
  })
  for (let i = 0; i < 20; i++) await Promise.resolve()
  return { port, events, reply }
}

const settle = async () => { for (let i = 0; i < 20; i++) await Promise.resolve() }

describe("sample port", () => {
  it("sends a valid copy of 21 jobs in four projects", async () => {
    const { events, reply } = await drain()
    expect(reply).toEqual({ stream: "w1", ok: true })
    const copy = events.filter((e) => e.type === "copy")
    expect(copy.length).toBeGreaterThan(1)
    expect(copy.at(-1)).toMatchObject({ last: true })
    const entries = copy.flatMap((e) => e.type === "copy" ? e.entries : [])
    expect(entries.filter((e) => !isRow(e))).toEqual([])
    const convs = entries.filter((e): e is Conversation => e.kind === "conversation")
    expect(convs).toHaveLength(21)
    expect(new Set(convs.map((c) => c.projectId)).size).toBe(4)
    expect(new Set(convs.map((c) => c.agent))).toEqual(new Set(["opencode", "omp", "pi", "claude", "codex"]))
    expect(events.map((e) => e.seq)).toEqual(events.map((_, i) => i + 1))
  })

  it("is the same on every run", async () => {
    const a = await drain()
    const b = await drain()
    a.port.step(20_000); b.port.step(20_000)
    await settle()
    expect(JSON.stringify(a.events)).toBe(JSON.stringify(b.events))
  })

  it("plays every batch it produces as valid records", async () => {
    const { port, events } = await drain()
    for (let t = 0; t < 20; t++) { port.step(1_000); await settle() }
    const batches = events.filter((e) => e.type === "batch")
    expect(batches.length).toBeGreaterThan(10)
    for (const b of batches) if (b.type === "batch") expect(b.entries.every(isRow)).toBe(true)
    expect(events.some((e) => e.type === "reset")).toBe(true)
  })

  it("pages older history and refuses a stale draft base", async () => {
    const { port } = await drain()
    const first = await port.older({ stream: "w1", conversationId: "c05", before: "c05-m121" })
    expect(first).toMatchObject({ next: "95" })
    const second = await port.older({ stream: "w1", conversationId: "c05", before: "c05-m121", page: "95" })
    expect("items" in second && second.items[0]).toMatchObject({ position: "71" })
    port.step(6_000)
    const saved = await port.draft({ stream: "w1", conversationId: "c09", base: "d1", text: "x" })
    expect(saved).toMatchObject({ error: "conflict", current: { rev: "d2" } })
  })
})
