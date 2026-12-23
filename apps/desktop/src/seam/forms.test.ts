import { describe, expect, it } from "vitest";
import { answerValue } from "./check";
import { isRow, recoverKey } from "./records";

const option = { id: "a", label: "First" }
const first = { id: "target", prompt: "Where?", options: [option], multi: false, allowText: false }
const second = {
  id: "note[]", prompt: "Where?", options: [], multi: false, allowText: true,
  when: { question: first.id, equals: ["a"] },
}
const request = {
  kind: "request", id: "q", rev: "1", conversationId: "c", generation: "g", runId: "r",
  state: "open", responseMode: "live", question: "Choose", action: { kind: "question", target: "project" },
}
const form = (...questions: unknown[]) => ({ ...request, form: { questions } })
const secret = { ...second, secret: true, required: false }

describe("whole forms", () => {
  it("requires one complete shape and an answerable kind", () => {
    const r = form(first, second)
    expect(isRow(r)).toBe(true)
    expect(isRow({ ...r, state: "answered", outcome: { decision: "answered" } })).toBe(true)
    for (const broken of [
      request, { ...r, choices: [option] }, { ...r, choices: null },
      { ...r, responseMode: "message" }, { ...r, action: { ...r.action, kind: "approval" } },
      { ...r, action: { ...r.action, command: "test" } },
      { ...r, state: "answered", outcome: { decision: "allowed" } },
      { ...r, state: "answered", outcome: { decision: "answered", choiceId: "a" } },
      { ...request, choices: [option, { ...option, acceptsText: true }] },
    ]) {
      expect(isRow(broken)).toBe(false)
      expect(recoverKey(broken)).toEqual({ kind: "request", id: "q" })
    }
  })

  it("requires unique identities, earlier conditions and valid defaults", () => {
    const many = Array.from({ length: 64 }, (_, i) => ({ ...first, id: String(i) }))
    expect(isRow(form(...many))).toBe(true)
    expect(isRow(form({ ...first, default: ["a"] }, { ...second, default: ["  "] }))).toBe(true)
    const pick = { ...first, allowText: true, multi: true }
    expect(isRow(form({ ...pick, default: ["a", "other"] }))).toBe(true)
    for (const broken of [
      form(), form(...many, first), form(first, first), form(second, first), form({ ...first, id: "" }),
      form({ ...first, options: [{ ...option, id: "" }] }),
      form({ ...first, options: [option, { ...option, label: "Different" }] }),
      form(first, { ...second, when: { question: second.id, equals: ["x"] } }),
      ...[[], ["a", "a"], [null]].map((equals) => form(first, { ...second, when: { question: first.id, equals } })),
      form({ ...first, default: ["other"] }), form({ ...pick, default: ["a", "a"] }),
      form({ ...pick, default: ["one", "two"] }), form({ ...pick, multi: false, default: ["a", "other"] }),
      form({ ...pick, default: ["\r"] }),
    ]) expect(isRow(broken)).toBe(false)
  })

  it("keeps an optional private question terminal-only with no defaults or answers", () => {
    const terminal = { responseMode: "terminal" }
    expect(isRow(form(first, secret))).toBe(false)
    expect(isRow({ ...form(first, secret), ...terminal })).toBe(true)
    expect(isRow({ ...form({ ...first, default: ["a"] }, secret), ...terminal })).toBe(false)
    expect(isRow({ ...form(first, { ...secret, options: [option] }), ...terminal })).toBe(false)
    const at = "2026-12-16T10:00:00Z"
    const read = (question: unknown) => isRow({
      kind: "message", id: "m", rev: "1", conversationId: "c", at, position: "1", author: "agent",
      state: "complete", requestId: "q", item: { id: "i", seq: 1, at, kind: "question", question },
    })
    const item = { questions: [first, secret], answerable: false }
    expect(read({ ...item, answered: { target: [] } })).toBe(true)
    expect(read({ ...item, answerable: true })).toBe(false)
    expect(read({ ...item, answered: { target: ["a"] } })).toBe(false)
    expect(read({ ...item, answeredInWords: [second.id] })).toBe(false)
    expect(read({ questions: [first, second], answeredInWords: [second.id] })).toBe(true)
  })

  it("counts UTF-8 bytes without trimming or replacing characters", () => {
    for (const value of [" ", "\n\t", "🌲".repeat(1024)]) expect(answerValue(value)).toBe(true)
    for (const value of ["", "\r", "\0", "\u009f", "\ud800", "🌲".repeat(1024) + "x"]) {
      expect(answerValue(value)).toBe(false)
    }
  })
})

it("accepts a reason on live and terminal offers and validates each choice role", () => {
  const row = { ...request, unanswerable: "Review the plan in the terminal.",
    choices: [{ ...option, role: "allow" }, { id:"b", label:"Later", role:"deny" }] }
  expect(isRow(row)).toBe(true)
  expect(isRow({ ...row, responseMode:"terminal" })).toBe(true)
  expect(isRow({ ...row, state:"answered" })).toBe(false)
  expect(isRow({ ...row, choices:[{ ...option, role:"skip" }] })).toBe(false)
})
