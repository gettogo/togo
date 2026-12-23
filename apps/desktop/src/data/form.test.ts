import { describe, expect, it } from "vitest";
import type { HarnessQuestion } from "../seam/harness";
import { fill, matches, wordsIssue, type Field } from "./form";

const a: HarnessQuestion = { id: "a", prompt: "Which?", multi: true, allowText: true, options: [
  { id: "x", label: "First" }, { id: "y", label: "Second" },
], default: ["y", "other"] }
const b: HarnessQuestion = { id: "b", prompt: "Which?", multi: false, allowText: true, options: [],
  when: { question: "a", equals: ["x"] }, default: ["open"] }
const c: HarnessQuestion = { ...b, id: "c", when: { question: "b", equals: ["open"] }, default: ["last"] }

describe("answering a whole request", () => {
  it("takes confirmed defaults only on the active branch, even through another condition", () => {
    const draft = new Map<string, Field>()
    const read = () => fill([a,b,c], draft, "claude").answers
    expect(read()).toEqual([{ questionId: "a", optionIds: ["y"], text: "other" }])
    draft.set("a", { picks: ["y", "x"], text: "  one, two\n" })
    const expected = [{ questionId: "a", optionIds: ["x","y"], text: "  one, two\n" },
      { questionId: "b", text: "open" }, { questionId: "c", text: "last" }]
    expect(read()).toEqual(expected)
    expect(matches([a,b,c], expected, "claude")).toBe(true)
    expect(matches([a,b,c], expected.slice(0, 2), "claude")).toBe(false)
    draft.set("a", { picks: ["y"], text: "" })
    expect(read()).toEqual([{ questionId: "a", optionIds: ["y"] }])
    expect(matches([a,b,c], [{questionId:"a",optionIds:["y"]}, {questionId:"c",text:"last"}], "claude")).toBe(false)
  })
  it("accepts deliberate omission, never an inactive secret or an invalid selection", () => {
    expect(matches([{ ...a, required: false }], [], "opencode")).toBe(true)
    expect(matches([a], [], "codex")).toBe(false)
    expect(fill([a,{...b, secret: true}], new Map(), "claude").answers).toBeNull()
    for (const optionIds of [["y","x"], ["x","x"], [], ["z"]]) {
      expect(matches([a], [{questionId:"a",optionIds}], "opencode")).toBe(false)
    }
    expect(matches([{...a,multi:false}], [{questionId:"a",optionIds:["x"],text:"extra"}], "claude")).toBe(false)
  })
  it("never substitutes choices for words or accepts text a route cannot preserve", () => {
    expect(wordsIssue("claude", a.options, "  First ")).toMatch(/Select that choice/)
    expect(wordsIssue("claude", a.options, "  x ")).toMatch(/Select that choice/)
    expect(wordsIssue("opencode", a.options, "  First ")).toBeNull()
    expect(wordsIssue("codex", a.options, "  ")).toBeTruthy()
    expect(wordsIssue("codex", [], "🙂".repeat(1024))).toBeNull()
    expect(wordsIssue("codex", [], "🙂".repeat(1025))).toBeTruthy()
    for (const agent of ["opencode", "opencode2"]) {
      const numeric = (text: string) => matches([{ ...a, id: "n#" }], [{ questionId: "n#", text }], agent)
      expect(numeric("1.5")).toBe(true)
      for (const text of ["NaN", "null", "1.00", "9007199254740993"]) expect(numeric(text)).toBe(false)
    }
  })
})
