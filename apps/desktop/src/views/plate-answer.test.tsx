// @vitest-environment jsdom
import { cleanup, render } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import { Plate } from "./Plate";
import type { Question } from "./props";

afterEach(cleanup);

const base: Question = {
  id: "q1", rev: "1", conversationId: "c1", runId: "u1", question: "Run it?", agent: "Pi", projectName: "atlas",
  machine: "Sample machine", action: { kind: "command", target: "t", command: "make test" },
  choices: [{ id: "allow", label: "Allow once" }, { id: "deny", label: "Deny" }], responseMode: "live", state: "open",
};
const list: Question = { ...base, question: "Which branch?", action: { kind: "question", target: "" }, choices: [{ id: "a", label: "main" }, { id: "b", label: "next" }, { id: "o", label: "Other" }] };
const draw = (q: Question, onAnswer: ((shown: { stream: string | null; requestId: string; rev: string }, c: string | import("../seam/types").Answer) => void) | null = () => {}) =>
  render(<Plate q={q} run={null} arrive={false} inPane now={0} onShowStep={() => {}} {...(onAnswer ? { onAnswer } : {})} />).container;
const choices = (c: HTMLElement) => [...c.querySelectorAll<HTMLElement>("[data-choice]")].map((b) => b.dataset.choice);

describe("answers in the question", () => {
  it("has no control while the record does not allow an answer from here, and says where to answer", () => {
    const c = draw(base);
    expect(choices(c)).toEqual([]);
    expect(c.textContent).toContain("Answer in the terminal on Sample machine");
    expect(c.textContent).toContain("Togo can’t send this answer to Pi.");
    expect(c.querySelector(".cmd")).not.toBeNull();
    expect(c.textContent).not.toContain("Allow once");
  });

  it("has no control without a way to send, whatever the record says", () => {
    expect(choices(draw({ ...base, answerable: ["allow", "deny"] }, null))).toEqual([]);
  });

  it("explains where Pi takes the answer, without rows that look like buttons", () => {
    // The request can be live even when the conversation offers no answer action.
    const c = draw({ ...list, question: "Overwrite existing release v2.3.1?", machine: "Mac",
      choices: [{ id: "1", label: "Yes" }, { id: "2", label: "No" }] });
    expect(c.querySelector("button, .choices, [data-choice]")).toBeNull();
    const described = c.querySelector(".plate")!.getAttribute("aria-describedby")!;
    expect(document.getElementById(described)?.textContent).toContain("Choose Yes or No in the terminal on Mac.");
    expect(c.textContent).toContain("Togo can’t send this answer to Pi.");
    expect(c.textContent).toContain("atlas");
  });

  it("keeps longer terminal options readable without numbering them as controls", () => {
    const c = draw(list);
    expect([...c.querySelectorAll("ul li")].map((el) => el.textContent)).toEqual(["main", "next", "Other"]);
    expect(c.querySelector("button, .choices, [data-choice]")).toBeNull();
    expect(c.textContent).toContain("Answer in the terminal on Sample machine.");
  });

  it("gives a command one button for each choice it may send, and no terminal line", () => {
    const c = draw({ ...base, answerable: ["allow", "deny"] });
    expect(choices(c)).toEqual(["allow", "deny"]);
    expect(c.textContent).not.toContain("Answer in the terminal");
    expect(c.querySelector("[data-stand-in]")).toBeNull();
  });

  it("keeps the scope on the button and resets the evidence when the command changes", () => {
    const detail = "Allows future requests too. The saved rule may cover more than this request.";
    const label = "Always allow · " + detail;
    const first = { ...base, choices: [{ id: "always", label: "Always allow", detail }], answerable: ["always"] };
    const plate = (q: Question) =>
      <Plate q={q} run={null} arrive={false} inPane now={0} onShowStep={() => {}} onAnswer={() => {}} />;
    const view = render(plate(first));
    const button = view.getByRole("button", { name: label });
    const panel = view.container.querySelector<HTMLElement>(".plate")!;
    const command = panel.querySelector("pre")!;
    panel.scrollTop = 100;
    command.scrollTop = 50;
    view.rerender(plate({ ...first, rev: "2", action: { ...first.action, command: "make build" } }));
    expect(view.getByRole("button", { name: label })).toBe(button);
    expect(panel.scrollTop).toBe(0);
    expect(panel.querySelector("pre")!.scrollTop).toBe(0);
  });

  it("makes the lines of a list the controls, and leaves a line that needs typed text as words", () => {
    const c = draw({ ...list, answerable: ["a", "b"] });
    expect(choices(c)).toEqual(["a", "b"]);
    expect([...c.querySelectorAll(".choices li")].map((li) => li.textContent)).toEqual(["main", "next", "Other"]);
    expect(c.querySelector(".keys .btn")).toBeNull();
  });

  it("has no control once the question is no longer open", () => {
    expect(choices(draw({ ...base, state: "claimed", answerable: ["allow"] }))).toEqual([]);
  });

  it.each([
    [{ choiceId: "allow", phase: "sending" }, "Sending your answer"],
    [{ choiceId: "allow", phase: "sent" }, "Answer on its way"],
    [{ choiceId: "allow", phase: "unknown" }, "Your answer may have reached the agent. The terminal on Sample machine shows whether it did."],
    [{ choiceId: "allow", phase: "refused", reason: "inactive" }, "Not sent. The window was not in front."],
    [{ choiceId: "allow", phase: "refused", reason: "already_claimed" }, "Already answered elsewhere."],
    [{ choiceId: "allow", phase: "refused", reason: "conflict" }, "Not sent. The question changed."],
  ] as const)("says what became of an answer given here: %o", (given, words) => {
    const c = draw({ ...base, given });
    expect(c.querySelector(".given")?.textContent).toBe(words);
    expect(choices(c)).toEqual([]);
  });

  it("offers the answer again after one that was not sent", () => {
    const c = draw({ ...base, answerable: ["allow", "deny"], given: { choiceId: "allow", phase: "refused", reason: "offline" } });
    expect(choices(c)).toEqual(["allow", "deny"]);
    expect(c.querySelector(".given")?.textContent).toBe("Not sent. The helper is not reachable.");
  });
});

describe("inspecting a request before answering", () => {
  it("names both kinds of missing text before showing a screen preview", () => {
    const c = draw({ ...base, action: { ...base.action, source: "screen", redacted: true, omittedBytes: 17 } });
    const note = c.querySelector(".inspection-notes");
    expect(note?.textContent).toContain("terminal screen");
    expect(note?.textContent).toContain("17 bytes not shown");
    expect(note?.textContent).toContain("Some text is hidden");
    expect(c.textContent!.indexOf("Some text is hidden")).toBeLessThan(c.textContent!.indexOf("make test"));
  });

  it("shows the inspected text of a permission delivered as a question, even with a project name", () => {
    const c = draw({ ...list, action: { kind: "question", subjectKind: "file", source: "hook", target: "a/b  c.txt" } });
    expect(c.querySelector(".cmd pre")?.textContent).toContain("a/b  c.txt");
  });

  it("leaves a secret in the terminal without even a disabled input", () => {
    const c = draw({ ...list, choices: [], responseMode: "terminal", fields: [
      { id: "private", prompt: "Sign in?", options: [], secret: true, multi: false, allowText: true },
    ] });
    expect(c.textContent).toContain("Sign in?");
    expect(c.querySelector("textarea, input, [data-choice]")).toBeNull();
  });
});

it("explains a refused plan before the person can press anything", () => {
  const why = "The terminal does not show the plan’s text exactly. Answer in the terminal.";
  const c = draw({ ...list, responseMode: "terminal", unanswerable: why,
    action: { kind: "question", source: "hook", subjectKind: "text", target: "Review the plan." } });
  expect(c.textContent).toContain(why);
  expect(c.textContent).toContain("Review the plan.");
  expect(choices(c)).toEqual([]);
});
