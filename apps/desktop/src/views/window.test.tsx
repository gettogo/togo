// @vitest-environment jsdom
import { cleanup, fireEvent, render } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import type { LineItem, Question } from "./props";
import { Window, type OpenConversation } from "./Window";

// A wide window: the facing page stands beside the conversation.
beforeEach(() => {
  window.matchMedia = ((query: string) => ({ matches: false, media: query, addEventListener() {}, removeEventListener() {} })) as unknown as typeof window.matchMedia;
});

afterEach(() => {
  cleanup();
  localStorage.clear();
});

const q: Question = {
  id: "q1", rev: "1", conversationId: "c1", question: "Run the tests?", agent: "Pi", projectName: "atlas", machine: "Sample machine",
  action: { kind: "command", target: "atlas", command: "pnpm test" }, choices: [{ id: "y", label: "Allow once" }], responseMode: "live", state: "open",
};
const conv = (asking: boolean): OpenConversation => {
  const items: LineItem[] = [{ kind: "prompt", id: "m1", rev: "1", text: "Fix it.", at: "", state: "complete" }];
  if (asking) items.push({ kind: "question", id: "m2", rev: "1", requestId: "q1" });
  return {
    head: { id: "c1", title: "Fix it", agent: "Pi", projectName: "atlas", availability: "online", history: "complete", hasOlder: false, loadingOlder: false },
    items, questions: asking ? new Map([["q1", q]]) : new Map(), running: !asking, lastRun: null,
  };
};
const win = (asking: boolean) => (
  <Window groups={[]} machine={{ name: "Sample machine", phase: "following", verifiedAt: null }} openId="c1" conversation={conv(asking)}
    draft={{ conversationId: "c1", text: "", rev: null, status: "saved" }} conflict={null}
    onOpen={() => {}} onOlder={() => {}} onDraft={() => {}} onResolve={() => {}} />
);

describe("facing page", () => {
  it("stays closed when a question arrives, and opens when the reader chooses it", () => {
    const { rerender, getByText, container } = render(win(false));
    fireEvent.click(container.querySelector("#facing .shut")!);
    expect(container.querySelector("#facing")).toBeNull();

    rerender(win(true));
    expect(container.querySelector("#facing")).toBeNull();
    // The focus is wherever the reader left it, not on the question.
    expect(document.activeElement).toBe(document.body);

    fireEvent.click(getByText("Run the tests?", { selector: ".qline mark" }));
    expect(container.querySelector("#facing")).not.toBeNull();
  });

  it("remembers being closed for the next window", () => {
    const first = render(win(false));
    fireEvent.click(first.container.querySelector("#facing .shut")!);
    first.unmount();
    const again = render(win(true));
    expect(again.container.querySelector("#facing")).toBeNull();
  });
});

describe("what is current", () => {
  it("does not put a question that is no longer current on the facing page or the dock", () => {
    const c = conv(true);
    const old: Question = { ...q, state: "old" };
    const { container } = render(
      <Window groups={[]} machine={{ name: "Sample machine", phase: "following", verifiedAt: null }} openId="c1"
        conversation={{ ...c, questions: new Map([["q1", old]]) }}
        draft={{ conversationId: "c1", text: "", rev: null, status: "saved" }} conflict={null}
        onOpen={() => {}} onOlder={() => {}} onDraft={() => {}} onResolve={() => {}} />,
    );
    expect(container.querySelector("#facing-title")!.textContent).toBe("This run");
    expect(container.querySelector(".dock .dq")).toBeNull();
    expect(container.querySelector(".qline small")!.textContent).toBe("No longer current");
  });

  it("speaks only of the steps it can see for a run", () => {
    const c = conv(false);
    const { container } = render(
      <Window groups={[]} machine={{ name: "Sample machine", phase: "following", verifiedAt: null }} openId="c1"
        conversation={{ ...c, running: false, lastRun: { id: "r1", phase: "completed", startedAt: "2026-12-16T10:00:00Z", endedAt: "2026-12-16T10:01:00Z", steps: null, filesChanged: null } }}
        draft={{ conversationId: "c1", text: "", rev: null, status: "saved" }} conflict={null}
        onOpen={() => {}} onOlder={() => {}} onDraft={() => {}} onResolve={() => {}} />,
    );
    expect(container.querySelector("#facing")!.textContent).not.toMatch(/took no/);
    expect(container.querySelector("#facing")!.textContent).toMatch(/No steps from this run are shown here/);
  });
});

describe("app menu", () => {
  it("takes Find, Split and Focus as events from the native menu", async () => {
    const { container } = render(win(false));
    fireEvent(window, new Event("togo:focus"));
    expect(container.querySelector(".win.focus")).not.toBeNull();
    fireEvent(window, new Event("togo:split"));
    expect(container.querySelector(".win.split")).not.toBeNull();
    fireEvent(window, new Event("togo:focus"));
    fireEvent(window, new Event("togo:find"));
    expect(container.querySelector(".win.split")).not.toBeNull();
    await new Promise((r) => setTimeout(r, 50));
    expect(document.activeElement).toBe(container.querySelector(".idx .find"));
  });
});
