// @vitest-environment jsdom
import { cleanup, fireEvent, render } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { LineItem, Question, Work } from "./props";
import { formsOf } from "./adapt";
import { itemMsg } from "../data/rows";
import { plateQuestion, runOf, Window, type OpenConversation } from "./Window";

beforeEach(() => {
  window.matchMedia = ((query: string) => ({ matches: false, media: query, addEventListener() {}, removeEventListener() {} })) as unknown as typeof window.matchMedia;
});

afterEach(() => {
  cleanup();
  localStorage.clear();
  vi.restoreAllMocks();
});

// Moves the clock the question's guard reads.
const later = (ms: number) => { const t = performance.now() + ms; vi.spyOn(performance, "now").mockReturnValue(t); };

const q: Question = {
  id: "q1", rev: "1", conversationId: "c1", runId: "r1", question: "Run the tests?", agent: "Pi", projectName: "atlas", machine: "Sample machine",
  action: { kind: "command", target: "atlas", command: "pnpm test" }, choices: [{ id: "y", label: "Allow once" }], responseMode: "live", state: "open",
};
const tests = (state: Work["state"]): LineItem => ({
  kind: "work", id: "m3", rev: "1", runId: "r1",
  work: { id: "m3", title: "Run the tests", category: "shell", state, input: "pnpm test", inputKind: "command", output: state === "running" ? null : "ok 12", exitCode: state === "running" ? null : 0, startedAt: "2026-12-16T10:00:00Z", endedAt: state === "running" ? null : "2026-12-16T10:00:02Z", files: [] },
});
const conv = (asking: boolean, qs: Question = q, more: LineItem[] = []): OpenConversation => {
  const items: LineItem[] = [{ kind: "prompt", id: "m1", rev: "1", text: "Fix it.", at: "", state: "complete" }];
  if (asking) items.push({ kind: "question", id: "m2", rev: "1", requestId: qs.id }, ...more);
  return {
    head: { id: "c1", title: "Fix it", agent: "Pi", projectName: "atlas", projectMark: null, availability: "online", history: "complete", hasOlder: false, loadingOlder: false },
    items, questions: asking ? new Map([[qs.id, qs]]) : new Map(), running: !asking, lastRun: null,
  };
};
const win = (c: OpenConversation) => (
  <Window groups={[]} machine={{ name: "Sample machine", phase: "following", verifiedAt: null }} openId="c1" conversation={c}
    draft={{ conversationId: "c1", text: "", rev: null, status: "saved" }} conflict={null}
    onOpen={() => {}} onOlder={() => {}} onDraft={() => {}} onResolve={() => {}} />
);

describe("the question", () => {
  it("stands at the foot when it arrives and never takes the focus", () => {
    const { rerender, container } = render(win(conv(false)));
    expect(container.querySelector(".plate")).toBeNull();
    rerender(win(conv(true)));
    expect(container.querySelector(".plate h2")!.textContent).toBe("Run the tests?");
    expect(document.activeElement).toBe(document.body);
    // It says where to answer and offers no answer of its own.
    expect(container.querySelector(".plate")!.textContent).toContain("Answer in the terminal on Sample machine");
    expect(container.querySelectorAll(".plate button:not(.copy)")).toHaveLength(0);
  });

  it("is reached on purpose with Command-J", () => {
    const { container } = render(win(conv(true)));
    fireEvent.keyDown(window, { key: "j", metaKey: true });
    expect(document.activeElement).toBe(container.querySelector(".plate"));
  });

  it("is not on the line as well while it stands at the foot", () => {
    const { container } = render(win(conv(true)));
    expect(container.querySelector(".line [data-request]")).toBeNull();
  });

  it("does not show a question that is no longer current", () => {
    expect(plateQuestion(conv(true, { ...q, state: "old" }))).toBeNull();
    const { container } = render(win(conv(true, { ...q, state: "old" })));
    expect(container.querySelector(".plate")).toBeNull();
    expect(container.querySelector(".line [data-request] em")!.textContent).toBe("No longer current");
  });

  it("finds the run of an allowed command only by its exact text after the question", () => {
    const allowed: Question = { ...q, state: "answered", outcome: { decision: "allowed" } };
    expect(runOf(conv(true, allowed, [tests("ok")]), allowed)?.id).toBe("m3");
    const other = tests("ok") as Extract<LineItem, { kind: "work" }>;
    expect(runOf(conv(true, allowed, [{ ...other, work: { ...other.work, input: "pnpm test --watch" } }]), allowed)).toBeNull();
    expect(runOf(conv(true, q, [tests("ok")]), q)).toBeNull();
  });

  it("never turns a question that was not allowed into a run", () => {
    const denied: Question = { ...q, state: "answered", outcome: { decision: "denied" } };
    expect(runOf(conv(true, denied, [tests("ok")]), denied)).toBeNull();
    const unsaid: Question = { ...q, state: "answered" };
    expect(runOf(conv(true, unsaid, [tests("ok")]), unsaid)).toBeNull();
    // Allowed, but the step belongs to another run.
    const allowed: Question = { ...q, state: "answered", outcome: { decision: "allowed" } };
    const other = tests("ok") as Extract<LineItem, { kind: "work" }>;
    expect(runOf(conv(true, allowed, [{ ...other, runId: "r2" }]), allowed)).toBeNull();
    const { container } = render(win(conv(true, denied, [tests("ok")])));
    expect(container.querySelector(".plate .settled")!.textContent).toContain("Not allowed");
  });

  it("keeps the command in view while its run goes on, then folds into one row", () => {
    const allowed: Question = { ...q, state: "answered", outcome: { decision: "allowed" } };
    const { rerender, container } = render(win(conv(true, allowed, [tests("running")])));
    expect(container.querySelector(".plate .running")!.textContent).toContain("Running");
    rerender(win(conv(true, allowed, [tests("ok")])));
    const row = container.querySelector(".plate.folded .settled")!;
    expect(row.textContent).toContain("Run the tests");
    expect(row.tagName).toBe("BUTTON");
  });
});

describe("a run on evidence", () => {
  it("does not call an allowed command running while its step only waits", () => {
    const allowed: Question = { ...q, state: "answered", outcome: { decision: "allowed" } };
    const step = tests("running") as Extract<LineItem, { kind: "work" }>;
    const waiting = { ...step, work: { ...step.work, state: "waiting" as const, output: null, endedAt: null, exitCode: null } };
    const { container, rerender } = render(win(conv(true, allowed, [waiting])));
    expect(container.querySelector(".plate")!.textContent).not.toContain("Running");
    expect(container.querySelector(".plate .slot")!.textContent).toBe("Allowed");
    rerender(win(conv(true, allowed, [step])));
    expect(container.querySelector(".plate .running")!.textContent).toContain("Running");
  });
});

describe("several questions", () => {
  const second: Question = { ...q, id: "q2", question: "Delete the cache?", action: { kind: "command", target: "atlas", command: "rm -rf .cache" } };
  const two = (): OpenConversation => {
    const c = conv(true);
    return { ...c, items: [...c.items, { kind: "question", id: "m3", rev: "1", requestId: "q2" }], questions: new Map([["q1", q], ["q2", second]]) };
  };

  it("shows every pending question with all it holds: the first open, the others on request", () => {
    const { container, getByText } = render(win(two()));
    expect(container.querySelector(".plate h2")!.textContent).toBe("Run the tests?");
    const other = getByText("Delete the cache?").closest("button")!;
    expect(other.getAttribute("aria-expanded")).toBe("false");
    later(600);
    fireEvent.click(other);
    expect(container.querySelector(".other-in pre")!.textContent).toBe("rm -rf .cache");
    expect(container.querySelector(".line [data-request]")).toBeNull();
  });

  it("swallows a press in the first moment after it appears, and takes one after", () => {
    const { getByText } = render(win(two()));
    const other = getByText("Delete the cache?").closest("button")!;
    const down = fireEvent.mouseDown(other);
    fireEvent.click(other);
    expect(down).toBe(false);
    expect(other.getAttribute("aria-expanded")).toBe("false");
    later(600);
    fireEvent.mouseDown(other);
    fireEvent.click(other);
    expect(other.getAttribute("aria-expanded")).toBe("true");
  });

  it("names a file or an address as the target, and shows a single choice", () => {
    const file: Question = { ...q, action: { kind: "edit", target: "src/money.ts" }, choices: [{ id: "ok", label: "Allow this edit" }] };
    const { container } = render(win(conv(true, file)));
    expect(container.querySelector(".plate .where")!.textContent).toBe("src/money.ts");
    expect([...container.querySelectorAll(".plate .choices li")].map((l) => l.textContent)).toEqual(["Allow this edit"]);
  });
});

describe("a form", () => {
  const fields = [
    { id: "port", header: "Database", prompt: "Which port?", options: [{ id: "a", label: "5432" }], multi: false, allowText: true },
    { id: "data", prompt: "Load the sample data?", options: [{ id: "y", label: "Yes" }, { id: "n", label: "No" }], multi: false, allowText: false },
    { id: "mail", prompt: "Which email?", options: [], multi: false, allowText: true },
  ];

  it("is read from the conversation's record, which holds all its questions", () => {
    const entries = [{ kind: "message" as const, live: true, text: null, message: itemMsg("m9", "9", { id: "i9", seq: 9, at: "2026-12-16T10:00:00Z", kind: "question", question: { questions: fields, requestId: "q1" } }, { requestId: "q1" }) }];
    expect(formsOf(entries).get("q1")!.map((f) => f.prompt)).toEqual(["Which port?", "Load the sample data?", "Which email?"]);
  });

  it("says it is a form, shows every question and says where to fill it in, with nothing numbered as a choice", () => {
    const form: Question = { ...q, action: { kind: "question", target: "ledger" }, responseMode: "terminal",
      choices: [{ id: "a", label: "5432" }], form: [
        { id: "port", header: "Database", prompt: "Which port?", options: ["5432"], allowText: true, multi: false },
        { id: "data", prompt: "Load the sample data?", options: ["Yes", "No"], allowText: false, multi: false },
        { id: "mail", prompt: "Which email?", options: [], allowText: true, multi: false },
      ] };
    const { container } = render(win(conv(true, form)));
    expect(container.querySelector(".plate .form-note")!.textContent).toBe("A form with 3 questions.");
    expect([...container.querySelectorAll(".plate .form li span")].map((x) => x.textContent)).toEqual(["Which port?", "Load the sample data?", "Which email?"]);
    expect(container.querySelector(".plate .choices")).toBeNull();
    expect(container.querySelector(".plate .answer-at")!.textContent).toBe("Fill out the form in the terminal on Sample machine");
  });
});

describe("app menu", () => {
  it("takes Find, Split and Focus as events from the native menu", async () => {
    const { container } = render(win(conv(false)));
    fireEvent(window, new Event("togo:focus"));
    expect(container.querySelector(".win.focus")).not.toBeNull();
    expect(container.querySelector(".list")).toBeNull();
    fireEvent(window, new Event("togo:split"));
    expect(container.querySelector(".win.split")).not.toBeNull();
    fireEvent(window, new Event("togo:focus"));
    fireEvent(window, new Event("togo:find"));
    expect(container.querySelector(".win.split")).not.toBeNull();
    await new Promise((r) => setTimeout(r, 50));
    expect(document.activeElement).toBe(container.querySelector(".find input"));
  });
});
