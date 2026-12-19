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
const draw = (q: Question, onAnswer: ((shown: { stream: string | null; requestId: string; rev: string }, c: string) => void) | null = () => {}) =>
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
