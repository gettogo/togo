import { describe, expect, it } from "vitest";
import { isRow, projectMarkOf, recoverKey, type Conversation } from "./records";

type Frame = { params?: unknown, result?: unknown }
type Fixture = { description: string, frames: Frame[] }

const fixtures = import.meta.glob<Fixture>([
  "../../../../protocol/v1/workspace/fixtures/*.json",
  "../../../../protocol/v1/workspace/fixtures/forms/*.json",
], { eager: true, import: "default" })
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
    expect(all.some(([file, row]) => file === "whole.json" && obj(row).form)).toBe(true)
  })

  it("accepts every record in the fixtures", () => {
    const refused = all.filter(([, row]) => !isRow(row)).map(([file, row]) => `${file} ${obj(row).id}`)
    expect(refused).toEqual([])
  })

  it("reads inspection metadata on the snapshot request without accepting a damaged target", () => {
    const request = obj(all.find(([file, row]) => file === "07-snapshot.json" && obj(row).id === "q2")?.[1])
    const original = obj(request.action)
    const reads = (action: unknown) => isRow({ ...request, action })
    expect(reads(original)).toBe(true)
    const native = { ...original, kind: "question", subjectKind: "command", source: "hook" }
    expect(reads(native)).toBe(true)
    expect(reads({ ...native, subjectKind: "file" })).toBe(false)
    expect(reads({ ...native, subjectKind: "patch" })).toBe(true)
    expect(reads({ ...native, subjectKind: "" })).toBe(false)
    expect(reads({ ...native, subjectKind: "patch", target: "x".repeat(16385) })).toBe(false)
    expect(reads({ ...native, kind: "file" })).toBe(false)
    expect(reads({ ...original, kind: "question", source: "hook" })).toBe(false)
    for (const source of ["hook", "dialog", "screen"]) {
      expect(reads({ ...original, command: ">out\n\nrun\t  next", source, omittedBytes: 12, redacted: true })).toBe(true)
    }
    expect(reads({ kind: "text", target: "No request text supplied", source: "missing" })).toBe(true)
    for (const extra of [{ source: "guess" }, { redacted: false }, { omittedBytes: 0 },
      { source: "hook", omittedBytes: -1 }, { source: "hook", redacted: null },
      { source: "hook", command: "界".repeat(5500) }, { source: "screen", kind: "file" },
      { source: "hook", other: true }]) {
      expect(reads({ ...original, ...extra })).toBe(false)
    }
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

  it("keeps a choice’s scope and rejects an unreadable scope", () => {
    const request = {
      kind: "request", id: "q", rev: "1", conversationId: "c", generation: "g", runId: "r",
      question: "Run?", action: { kind: "command", target: "atlas", command: "make" },
      state: "open", responseMode: "live",
    }
    const row = (detail: unknown) => ({
      ...request, choices: [{ id: "always", label: "Always allow", role: "other", detail }],
    })
    expect(isRow(row("Allows future requests too."))).toBe(true)
    for (const bad of [false, null, ""]) expect(isRow(row(bad))).toBe(false)
  })

  const message = {
    kind: "message", id: "m", rev: "1", conversationId: "c", at: "2026-12-16T10:00:00Z",
    position: "9223372036854775807", author: "agent", state: "complete", body: "x",
  }

  it("accepts new optional message fields but still checks the known ones", () => {
    const withdrawn = { ...message, author: "user", state: "withdrawn", commandId: "send", reason: "The agent stopped." }
    expect(isRow({ ...withdrawn, future: { value: true } })).toBe(true)
    expect(isRow({ ...withdrawn, reason: 7 })).toBe(false)
    expect(isRow({ ...withdrawn, reason: "" })).toBe(false)
    expect(isRow({ ...withdrawn, author: "agent" })).toBe(false)
    expect(isRow({ ...withdrawn, state: "complete" })).toBe(false)
    const { commandId: _, ...unowned } = withdrawn
    expect(isRow(unowned)).toBe(false)
  })

  it("checks the conditions between fields", () => {
    expect(isRow(message)).toBe(true)
    expect(isRow({ ...message, position: "9223372036854775808" })).toBe(false)
    expect(isRow({ ...message, position: "0" })).toBe(false)
    expect(isRow({ ...message, bodyRef: "r" })).toBe(false)
    expect(isRow({ ...message, extra: 1 })).toBe(true)
    const { body: _, ...bare } = message
    expect(isRow(bare)).toBe(false)
    expect(isRow({ ...bare, item: { id: "i", seq: 1, at: message.at, kind: "approval", approval: { requestId: "r_abcdefghij" } } })).toBe(false)
    expect(isRow({ kind: "receipt", id: "k", rev: "1", state: "refused" })).toBe(false)
    expect(isRow({ kind: "receipt", id: "k", rev: "1", state: "settled", reason: "sent_only", messageId: "m" })).toBe(true)
    expect(isRow(null)).toBe(false)
  })

  it("takes a change only whole: every field set, none empty, none added", () => {
    const change = {
      kind: "change", id: "d", rev: "1", conversationId: "c", runId: "u", base: "b", head: "worktree",
      path: "src/a.ts", patchRef: "digest",
    }
    expect(isRow(change)).toBe(true)
    // The path is the run's own name for the file and is not judged here.
    expect(isRow({ ...change, path: "/tmp/a b/../é.ts" })).toBe(true)
    for (const field of ["id", "rev", "conversationId", "runId", "base", "head", "path", "patchRef"] as const) {
      const { [field]: _, ...short } = change
      expect(isRow(short)).toBe(false)
      expect(isRow({ ...change, [field]: "" })).toBe(false)
      expect(isRow({ ...change, [field]: 1 })).toBe(false)
    }
    expect(isRow({ ...change, text: "+line\n" })).toBe(false)
    expect(recoverKey({ ...change, path: "" })).toEqual({ kind: "change", id: "d" })
    const fixture = all.find(([, row]) => obj(row).kind === "change")?.[1]
    expect(isRow(fixture)).toBe(true)
  })

  const conversation = {
    kind: "conversation", id: "c", rev: "1", projectId: "p", updatedAt: "2026-12-16T10:00:00Z",
    title: "Job", agent: "pi", route: "terminal", generation: "g", availability: "online", actions: [],
  }

  it("reads a project mark by its names and takes anything else as none", () => {
    const read = (projectMark?: unknown) => {
      const row = projectMark === undefined ? conversation : { ...conversation, projectMark }
      expect(isRow(row)).toBe(true)
      return projectMarkOf(row as Conversation)
    }
    expect(read({ mark: "kite", tint: "grove" })).toEqual({ mark: "kite", tint: "grove" })
    expect(read()).toBeNull()
    expect(read({ mark: "comet", tint: "grove" })).toBeNull()
    expect(read({ mark: "kite" })).toBeNull()
    expect(read({ mark: "Kite", tint: "kite" })).toBeNull()
    expect(read("kite")).toBeNull()
    expect(read(null)).toBeNull()
  })
})
