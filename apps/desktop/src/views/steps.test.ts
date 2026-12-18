import { describe, expect, it } from "vitest";
import type { LineItem, Work } from "./props";
import { currentSteps, groupSteps, summarize } from "./steps";

const work = (id: string, category: Work["category"], rest: Partial<Work> = {}): Work => ({
  id, title: `${category} ${id}`, category, state: "ok", input: null, inputKind: null, output: null, exitCode: null,
  startedAt: "2026-12-16T09:00:00Z", endedAt: "2026-12-16T09:00:05Z", files: [], ...rest,
});
const item = (w: Work, runId?: string): LineItem => ({ kind: "work", id: w.id, rev: "1", work: w, ...(runId ? { runId } : {}) });
const text = (id: string): LineItem => ({ kind: "text", id, rev: "1", text: "x", by: "", at: "", state: "complete" });

describe("tool steps on the line", () => {
  it("reads like the page: counts by kind, changes with their numbers", () => {
    const reads = ["a.ts", "b.ts", "a.ts"].map((f, i) => work(`r${i}`, "read", { input: f }));
    expect(summarize(reads).text).toBe("Read 2 files");
    const edits = [
      work("e1", "edit", { files: [{ path: "a.ts", add: 6, del: 1 }] }),
      work("e2", "write", { files: [{ path: "b.ts", add: 5, del: 0 }] }),
    ];
    const s = summarize([...reads, ...edits, work("s1", "shell")]);
    expect(s.text).toBe("Read 2 files, changed 2 files, ran 1 command");
    expect([s.add, s.del]).toEqual([11, 1]);
  });

  it("keeps a single step's own title", () => {
    expect(summarize([work("x", "shell", { title: "Run the tests" })]).text).toBe("Run the tests");
  });

  it("groups steps only while they follow each other", () => {
    const units = groupSteps([item(work("a", "read")), item(work("b", "read")), text("t"), item(work("c", "edit"))]);
    expect(units.map((u) => (u.kind === "steps" ? u.works.map((w) => w.id).join("+") : "text"))).toEqual(["a+b", "text", "c"]);
  });

  it("lists the steps of one run, wherever its prompts fall", () => {
    const p: LineItem = { kind: "prompt", id: "p2", rev: "1", text: "again", at: "", state: "queued" };
    const items = [item(work("old", "read"), "r0"), item(work("tool", "shell"), "r1"), p, item(work("next", "edit"), "r1")];
    expect(currentSteps(items, "r1").map((w) => w.id)).toEqual(["tool", "next"]);
    expect(currentSteps(items, null)).toEqual([]);
  });

  it("counts files only from recorded changes and says when edits did not finish", () => {
    const tried = [work("e1", "edit", { state: "cancelled", input: "a.ts" }), work("e2", "edit", { state: "interrupted", input: "b.ts" })];
    const s = summarize(tried);
    expect(s.text).toBe("2 edits, not finished");
    expect(s.done).toBe(false);
    expect(summarize([work("e3", "edit", { input: "a.ts" }), work("e4", "edit")]).text).toBe("Made 2 edits");
    expect(summarize([work("c1", "shell"), work("c2", "shell", { state: "interrupted" })]).text).toBe("2 commands, 1 not finished");
    expect(summarize([work("s1", "search"), work("s2", "search", { state: "running" })]).text).toBe("2 searches, 1 running");
    expect(summarize([work("r1", "read", { input: "a" }), work("r2", "read", { input: "b" })]).done).toBe(true);
  });
});

describe("changes that count", () => {
  it("sums only the files of steps recorded as done", () => {
    const files = [{ path: "a.ts", add: 5, del: 1 }];
    const sum = summarize([work("a", "edit", { files }), work("b", "edit", { files, state: "denied" }), work("c", "edit", { files, state: "running" })]);
    expect([sum.add, sum.del]).toEqual([5, 1]);
  });
});
