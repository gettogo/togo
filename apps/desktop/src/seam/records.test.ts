import { describe, expect, it } from "vitest";
import { isRow, recoverKey } from "./records";

type Frame = { params?: unknown, result?: unknown }
type Fixture = { description: string, frames: Frame[] }

const fixtures = import.meta.glob<Fixture>(
  "../../../../protocol/v1/workspace/fixtures/*.json", { eager: true, import: "default" })
const mixed = import.meta.glob<{ params: { put: unknown[] } }>(
  "../../../../protocol/v1/workspace/receive/mixed.json", { eager: true, import: "default" })

const obj = (v: unknown): Record<string, unknown> =>
  typeof v === "object" && v !== null ? v as Record<string, unknown> : {}

// Records appear as event puts, page items and receipts returned by commands.
function rowsOf(frame: Frame): unknown[] {
  const params = obj(frame.params)
  const result = obj(frame.result)
  const rows: unknown[] = Array.isArray(params.put) ? [...params.put] : []
  if (Array.isArray(result.items)) {
    rows.push(...result.items.filter((i) => !["patch", "body"].includes(obj(i).kind as string)))
  }
  if (typeof result.kind === "string") rows.push(result)
  return rows
}

describe("records", () => {
  const all = Object.entries(fixtures).flatMap(([file, fx]) =>
    fx.frames.flatMap(rowsOf).map((row) => [file.split("/").pop(), row] as const))

  it("finds the fixtures", () => {
    expect(Object.keys(fixtures).length).toBeGreaterThanOrEqual(31)
    expect(all.length).toBeGreaterThanOrEqual(112)
  })

  it("accepts every record in the fixtures", () => {
    const refused = all.filter(([, row]) => !isRow(row)).map(([file, row]) => `${file} ${obj(row).id}`)
    expect(refused).toEqual([])
  })

  it("covers every record kind", () => {
    const kinds = new Set(all.map(([, row]) => obj(row).kind))
    for (const k of ["conversation", "draft", "run", "request", "message", "receipt"]) {
      expect(kinds).toContain(k)
    }
  })

  it("refuses the damaged records of the receiver test and keeps their keys", () => {
    const put = Object.values(mixed)[0]!.params.put
    const verdicts = put.map((row) => [obj(row).id, isRow(row)])
    // Matches the schema: an unknown kind, null choices and a string for files fail.
    expect(verdicts).toEqual([["rich2", true], ["unknown", false], ["q2", false], ["rich14", false], ["rich4", true]])
    expect(recoverKey(put[2])).toEqual({ kind: "request", id: "q2" })
  })

  const message = {
    kind: "message", id: "m", rev: "1", conversationId: "c", at: "2026-12-16T10:00:00Z",
    position: "9223372036854775807", author: "agent", state: "complete", body: "x",
  }

  it("checks the closed shape and the conditions between fields", () => {
    expect(isRow(message)).toBe(true)
    expect(isRow({ ...message, position: "9223372036854775808" })).toBe(false)
    expect(isRow({ ...message, position: "0" })).toBe(false)
    expect(isRow({ ...message, bodyRef: "r" })).toBe(false)
    expect(isRow({ ...message, extra: 1 })).toBe(false)
    const { body: _, ...bare } = message
    expect(isRow(bare)).toBe(false)
    expect(isRow({ ...bare, item: { id: "i", seq: 1, at: message.at, kind: "approval", approval: { requestId: "r_abcdefghij" } } })).toBe(false)
    expect(isRow({ kind: "receipt", id: "k", rev: "1", state: "refused" })).toBe(false)
    expect(isRow({ kind: "receipt", id: "k", rev: "1", state: "settled", reason: "sent_only", messageId: "m" })).toBe(true)
    expect(isRow(null)).toBe(false)
  })

  it("takes a project's mark when the helper sends one, and only in its shape", () => {
    const conv = { kind: "conversation", id: "c", rev: "1", projectId: "p", updatedAt: "2026-12-16T10:00:00Z", title: "t",
      agent: "pi", route: "terminal", generation: "g", availability: "online", actions: [] }
    expect(isRow(conv)).toBe(true)
    expect(isRow({ ...conv, projectMark: { mark: "atlas", tint: "brook" } })).toBe(true)
    // A name the window does not know is still a readable record; the window shows the neutral mark.
    expect(isRow({ ...conv, projectMark: { mark: "unknown", tint: "unknown" } })).toBe(true)
    expect(isRow({ ...conv, projectMark: { mark: "atlas" } })).toBe(false)
    expect(isRow({ ...conv, projectMark: { mark: "atlas", tint: "", extra: 1 } })).toBe(false)
  })
})
