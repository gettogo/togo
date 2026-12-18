// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { Composer } from "./Composer";
import { List } from "./List";
import type { ConversationHead, LineItem, Machine, ProjectGroup, Work } from "./props";
import { Steps } from "./StepRows";
import { Talk } from "./Talk";
import { forgetReadingPositions } from "./useReadingPosition";

afterEach(() => {
  cleanup();
  forgetReadingPositions();
});

const machine: Machine = { name: "Sample machine", phase: "following", verifiedAt: null };
const row = (id: string, attention: "needs" | "working" = "working") =>
  ({ id, title: `Job ${id}`, agent: "Pi", attention, line: "", updatedAt: "2026-12-16T09:00:00Z", waiting: attention === "needs" ? 1 : 0 });
const groups = (ids: string[], needs: string[] = []): ProjectGroup[] =>
  [{ id: "p", name: "atlas", mark: null, rows: ids.map((i) => row(i, needs.includes(i) ? "needs" : "working")) }];

describe("list", () => {
  it("keeps focus on the same job when a new question arrives above it", () => {
    const onOpen = vi.fn();
    const props = { machine, openId: "a", find: "", finding: false, onFind: () => {}, onFinding: () => {}, onOpen, onHide: () => {}, now: Date.parse("2026-12-16T09:05:00Z") };
    const { rerender } = render(<List {...props} groups={groups(["a", "b", "c"])} />);
    const b = screen.getByText("Job b").closest("button")!;
    const a = screen.getByText("Job a").closest("button")!;
    a.focus();
    fireEvent.keyDown(a, { key: "ArrowDown" });
    expect(document.activeElement).toBe(b);

    rerender(<List {...props} groups={groups(["new", "a", "b", "c"], ["new"])} />);
    expect(document.activeElement).toBe(screen.getByText("Job b").closest("button"));
    expect(onOpen).not.toHaveBeenCalled();
    // Only Return opens, and it opens the focused job.
    fireEvent.click(document.activeElement!);
    expect(onOpen).toHaveBeenCalledWith("b");
  });
});

describe("reading position", () => {
  // jsdom has no layout: every stop is 100 px tall, one under the other, in a 300 px view.
  beforeAll(() => {
    const index = (el: HTMLElement) => [...el.parentElement!.children].indexOf(el);
    Object.defineProperty(HTMLElement.prototype, "offsetTop", { configurable: true, get() { return this.dataset.anchor ? index(this) * 100 : 0; } });
    Object.defineProperty(HTMLElement.prototype, "offsetHeight", { configurable: true, get() { return this.dataset.anchor ? 100 : 0; } });
    Object.defineProperty(HTMLElement.prototype, "clientHeight", { configurable: true, get() { return this.classList.contains("talk-in") ? 300 : 0; } });
    Object.defineProperty(HTMLElement.prototype, "scrollHeight", { configurable: true, get() { return this.querySelectorAll("[data-anchor]").length * 100; } });
  });

  const head: ConversationHead = { id: "c1", title: "Job", agent: "Pi", projectName: "atlas", projectMark: null, availability: "online", history: "complete", hasOlder: false, loadingOlder: false };
  const msg = (id: string, t = "text"): LineItem => ({ kind: "text", id, rev: "1", text: t, by: "", at: "", state: "complete" });
  const view = (items: LineItem[]) => (
    <Talk head={head} items={items} questions={new Map()} shown={null} covered={new Set()} paned onPlate={new Set()} now={0}
      onPick={() => {}} onOlder={() => {}} composer={null} />
  );
  const scroller = () => document.querySelector<HTMLElement>(".talk-in")!;

  it("keeps the line being read in place when older messages arrive above", () => {
    const live = ["m6", "m7", "m8", "m9", "m10"].map((i) => msg(i));
    const { rerender } = render(view(live));
    act(() => { scroller().scrollTop = 150; fireEvent.scroll(scroller()); });
    rerender(view([...["m1", "m2", "m3", "m4", "m5"].map((i) => msg(i)), ...live]));
    // m7 was 50 px above the top of the view; five older stops of 100 px now sit above it.
    expect(scroller().scrollTop).toBe(650);
    expect(screen.queryByText("New messages")).toBeNull();
  });

  it("finds the message that took the place of one in the middle of the line", () => {
    const items = ["m1", "m2", "m3", "m4", "m5", "m6", "m7", "m8"].map((i) => msg(i));
    const at = (list: LineItem[]) => (
      <Talk head={head} items={list} questions={new Map()} shown={null} covered={new Set()} paned onPlate={new Set()} now={0}
        onPick={() => {}} onOlder={() => {}} composer={null} refind={(id) => (id === "m3" ? "m3b" : null)} />
    );
    const { rerender } = render(at(items));
    act(() => { scroller().scrollTop = 220; fireEvent.scroll(scroller()); });
    // Same count, same ends: only the message being read was replaced.
    rerender(at(["m1", "m2", "m3b", "m4", "m5", "m6", "m7", "m8"].map((i) => msg(i))));
    expect(scroller().scrollTop).toBe(220);
  });

  it("does not carry a remembered position into another host or epoch", () => {
    const items = ["m1", "m2", "m3", "m4", "m5"].map((i) => msg(i));
    const at = (scope: string) => (
      <Talk scope={scope} head={head} items={items} questions={new Map()} shown={null} covered={new Set()} paned onPlate={new Set()} now={0}
        onPick={() => {}} onOlder={() => {}} composer={null} />
    );
    const first = render(at("h\u0000e1"));
    act(() => { scroller().scrollTop = 0; fireEvent.scroll(scroller()); });
    first.unmount();
    render(at("h\u0000e2"));
    expect(scroller().scrollTop).toBe(200);
  });

  it("draws a long conversation's newest stops first and the earlier ones on request", () => {
    const items = Array.from({ length: 500 }, (_, i) => msg(`m${i}`));
    render(view(items));
    expect(document.querySelectorAll(".line > li")).toHaveLength(300);
    expect(document.querySelector(".line > li")!.getAttribute("data-anchor")).toBe("m200");
    act(() => { fireEvent.click(screen.getByText("Show earlier messages")); });
    expect(document.querySelectorAll(".line > li")).toHaveLength(420);
    // A message at the end does not move the first one drawn.
    cleanup();
    const again = render(view(items));
    again.rerender(view([...items, msg("m500")]));
    expect(document.querySelector(".line > li")!.getAttribute("data-anchor")).toBe("m200");
  });

  it("follows new text only at the bottom, and otherwise offers New messages", () => {
    const items = ["m1", "m2", "m3", "m4", "m5"].map((i) => msg(i));
    const { rerender } = render(view(items));
    expect(scroller().scrollTop).toBe(200);
    rerender(view([...items, msg("m6")]));
    expect(scroller().scrollTop).toBe(300);

    act(() => { scroller().scrollTop = 0; fireEvent.scroll(scroller()); });
    rerender(view([...items, msg("m6"), msg("m7")]));
    expect(scroller().scrollTop).toBe(0);
    expect(screen.getByText("New messages")).toBeTruthy();
  });
});

describe("draft conflict", () => {
  it("shows both texts, keeps typing in mine, and resolves only on a choice", () => {
    const onChange = vi.fn();
    const onResolve = vi.fn();
    render(
      <Composer agent="Pi" asking={false} onChange={onChange} onResolve={onResolve} onShowSaved={() => {}}
        draft={{ conversationId: "c1", text: "Mine.", rev: "d2", status: "unsaved" }}
        conflict={{ mine: "Mine.", theirs: { rev: "d2", text: "Theirs." }, kept: true }} />,
    );
    expect(screen.getByText(/Both are kept/)).toBeTruthy();
    expect(screen.getByText("Theirs.")).toBeTruthy();
    const field = screen.getByLabelText("Draft for Pi") as HTMLTextAreaElement;
    expect(field.value).toBe("Mine.");
    fireEvent.change(field, { target: { value: "Mine, longer." } });
    expect(onChange).toHaveBeenCalledWith("Mine, longer.");
    expect(onResolve).not.toHaveBeenCalled();
    fireEvent.click(screen.getByText("Keep mine"));
    expect(onResolve).toHaveBeenCalledWith("mine");
  });

  it("says when mine is not kept yet", () => {
    render(
      <Composer agent="Pi" asking={false} onChange={() => {}} onResolve={() => {}} onShowSaved={() => {}}
        draft={{ conversationId: "c1", text: "Mine.", rev: "d2", status: "saving" }}
        conflict={{ mine: "Mine.", theirs: { rev: "d2", text: "Theirs." }, kept: false }} />,
    );
    expect(screen.queryByText(/Both are kept/)).toBeNull();
    expect(screen.getByText(/not kept yet/)).toBeTruthy();
  });

  it("offers a third text only copying or the saved versions, after a second press", () => {
    const onResolve = vi.fn();
    const onShowSaved = vi.fn();
    render(
      <Composer agent="Pi" asking={false} onChange={() => {}} onResolve={onResolve} onShowSaved={onShowSaved}
        draft={{ conversationId: "c1", text: "Third.", rev: "d4", status: "unsaved", third: true }} conflict={null} />,
    );
    expect(screen.getByText("Two other versions of this draft are saved. This one is not.")).toBeTruthy();
    expect(screen.queryByText("Keep mine")).toBeNull();
    expect(screen.queryByText("Use the other")).toBeNull();
    expect(screen.getByText("Copy this one")).toBeTruthy();
    fireEvent.click(screen.getByText("Show the saved versions"));
    expect(onShowSaved).not.toHaveBeenCalled();
    fireEvent.click(screen.getByText("Press again to drop this one"));
    expect(onShowSaved).toHaveBeenCalledTimes(1);
    expect(onResolve).not.toHaveBeenCalled();
  });

  it("lets a third text go only as it was copied or confirmed", async () => {
    const onShowSaved = vi.fn();
    let copied = () => {};
    const writeText = vi.fn(() => new Promise<void>((done) => { copied = done; }));
    vi.stubGlobal("navigator", { clipboard: { writeText } });
    const composer = (text: string, conversationId = "c1") => (
      <Composer agent="Pi" asking={false} onChange={() => {}} onResolve={() => {}} onShowSaved={onShowSaved}
        draft={{ conversationId, text, rev: "d4", status: "unsaved", third: true }} conflict={null} />
    );
    const { rerender } = render(composer("Third."));
    // The copy ends after one more letter was typed: it is not this text.
    fireEvent.click(screen.getByText("Copy this one"));
    rerender(composer("Third.x"));
    await act(async () => { copied(); });
    fireEvent.click(screen.getByText("Show the saved versions"));
    expect(onShowSaved).not.toHaveBeenCalled();
    // A confirming press counts for the text it was given for.
    rerender(composer("Third.xy"));
    fireEvent.click(screen.getByText("Show the saved versions"));
    expect(onShowSaved).not.toHaveBeenCalled();
    // And for its conversation.
    rerender(composer("Third.xy", "c2"));
    fireEvent.click(screen.getByText("Show the saved versions"));
    expect(onShowSaved).not.toHaveBeenCalled();
    fireEvent.click(screen.getByText("Press again to drop this one"));
    expect(onShowSaved).toHaveBeenCalledTimes(1);
    vi.unstubAllGlobals();
  });
});

describe("history", () => {
  it("says the terminal holds earlier messages when the history is partial", () => {
    const head: ConversationHead = { id: "c9", title: "Job", agent: "Pi", projectName: null, projectMark: null, availability: "online", history: "partial", hasOlder: false, loadingOlder: false };
    render(<Talk head={head} items={[]} questions={new Map()} shown={null} covered={new Set()} paned onPlate={new Set()} now={0}
      onPick={() => {}} onOlder={() => {}} composer={null} />);
    expect(document.querySelector(".hist")!.textContent).toBe("Earlier messages are in the terminal.");
  });
});

describe("tool steps", () => {
  const edit = (id: string, state: Work["state"], files: Work["files"] = []): Work => ({ id, title: `Edit ${id}`, category: "edit", state, input: null, inputKind: null, output: null, exitCode: null, startedAt: "", endedAt: "", files });

  it("says when steps did not finish, and claims no counts for them", () => {
    const { container } = render(<Steps works={[edit("a", "cancelled"), edit("b", "interrupted")]} shown={null} covered={new Set()} paned onPick={() => {}} />);
    expect(container.textContent).toContain("2 edits, not finished");
  });

  it("lists the files the steps changed, each leading to the step that recorded it", () => {
    const onPick = vi.fn();
    render(<Steps works={[edit("a", "ok", [{ path: "src/x/a.ts", add: 3, del: 1 }]), edit("b", "ok", [{ path: "src/x/b.ts", add: 5, del: 0 }])]} shown={null} covered={new Set()} paned onPick={onPick} />);
    expect(screen.getByText("Changed 2 files", { exact: false })).toBeTruthy();
    fireEvent.click(screen.getByText("b.ts"));
    expect(onPick).toHaveBeenCalledWith("b");
  });

  it("folds the files into the row while the work pane lists exactly them", () => {
    const works = [edit("a", "ok", [{ path: "src/x/a.ts", add: 3, del: 1 }]), edit("b", "ok", [{ path: "src/x/b.ts", add: 5, del: 0 }])];
    const { container, rerender } = render(<Steps works={works} shown="changes" covered={new Set(["a", "b"])} paned onPick={() => {}} />);
    expect(container.querySelector("[aria-label='Changed files']")).toBeNull();
    expect(container.querySelector(".step-h")!.getAttribute("aria-current")).toBe("true");
    rerender(<Steps works={works} shown="other" covered={new Set(["a"])} paned onPick={() => {}} />);
    expect(container.querySelectorAll(".frow")).toHaveLength(2);
  });

  it("says a proposed or refused change for what it is, and keeps its counts out of the sum", () => {
    const files = [{ path: "src/x/a.ts", add: 3, del: 1 }, { path: "src/x/b.ts", add: 2, del: 0 }];
    const { container } = render(<Steps works={[edit("a", "running", files)]} shown={null} covered={new Set()} paned onPick={() => {}} />);
    expect(container.querySelector(".step-h em")!.textContent).toBe("wants to change 2 files");
    expect(container.querySelector(".frow")).toBeNull();
    cleanup();
    const no = render(<Steps works={[edit("a", "ok", [files[0]!]), edit("b", "denied", files)]} shown={null} covered={new Set()} paned onPick={() => {}} />);
    expect(no.container.querySelector(".step-h em")!.textContent).toBe("1 failed");
    expect(no.container.querySelectorAll(".frow")).toHaveLength(1);
  });

  it("always shows a recorded exit code other than 0, also on a step said to be done", () => {
    const run: Work = { ...edit("a", "ok"), category: "shell", title: "Run the tests", input: "make test", inputKind: "command", output: "3 failed", exitCode: 2 };
    const { container } = render(<Steps works={[run]} shown={null} covered={new Set()} paned onPick={() => {}} />);
    expect(container.querySelector(".step-h em")!.textContent).toBe("exit 2");
  });

  it("names the files of a change still waiting when it opens in place, and counts none", () => {
    const wants: Work = { ...edit("a", "waiting", [{ path: "first.go", add: 2, del: 1 }]), endedAt: null };
    const { container } = render(<Steps works={[wants]} shown={null} covered={new Set()} paned={false} onPick={() => {}} />);
    fireEvent.click(container.querySelector(".step-h")!);
    expect(container.querySelector(".inplace")!.textContent).toBe("Wants to change:first.go");
    expect(container.textContent).not.toMatch(/\+2|changed 1/);
  });

  it("opens a step in place when no work pane stands beside the conversation", () => {
    const run: Work = { ...edit("a", "ok"), category: "shell", title: "Run the tests", input: "make test", inputKind: "command", output: "ok 12" };
    const { container } = render(<Steps works={[run]} shown={null} covered={new Set()} paned={false} onPick={() => {}} />);
    fireEvent.click(screen.getByText("Run the tests"));
    expect(container.querySelector(".inplace pre[aria-label^='Output']")!.textContent).toBe("ok 12");
  });
});
