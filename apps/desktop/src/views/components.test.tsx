// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { Command } from "./Command";
import { Conversation } from "./Conversation";
import { Dock } from "./Dock";
import { Index } from "./Index";
import { StepsStop } from "./StepsStop";
import type { ConversationHead, LineItem, Machine, ProjectGroup, Work } from "./props";
import { forgetReadingPositions } from "./useReadingPosition";

afterEach(() => {
  cleanup();
  forgetReadingPositions();
});

const machine: Machine = { name: "Sample machine", phase: "following", verifiedAt: null };
const row = (id: string, attention: "needs" | "working" = "working") =>
  ({ id, title: `Job ${id}`, agent: "Pi", attention, line: "", updatedAt: "2026-12-16T09:00:00Z", waiting: attention === "needs" ? 1 : 0 });
const groups = (ids: string[], needs: string[] = []): ProjectGroup[] =>
  [{ id: "p", name: "atlas", rows: ids.map((i) => row(i, needs.includes(i) ? "needs" : "working")) }];

describe("index", () => {
  it("keeps focus on the same job when a new question arrives above it", () => {
    const onOpen = vi.fn();
    const props = { machine, openId: "a", find: "", onFind: () => {}, onOpen };
    const { rerender } = render(<Index {...props} groups={groups(["a", "b", "c"])} />);
    const b = screen.getByText("Job b").closest("button")!;
    const a = screen.getByText("Job a").closest("button")!;
    a.focus();
    fireEvent.keyDown(a, { key: "ArrowDown" });
    expect(document.activeElement).toBe(b);

    rerender(<Index {...props} groups={groups(["new", "a", "b", "c"], ["new"])} />);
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
    Object.defineProperty(HTMLElement.prototype, "clientHeight", { configurable: true, get() { return this.classList.contains("scroll") ? 300 : 0; } });
    Object.defineProperty(HTMLElement.prototype, "scrollHeight", { configurable: true, get() { return this.querySelectorAll("[data-anchor]").length * 100; } });
  });

  const head: ConversationHead = { id: "c1", title: "Job", agent: "Pi", projectName: "atlas", availability: "online", history: "complete", hasOlder: false, loadingOlder: false };
  const msg = (id: string, t = "text"): LineItem => ({ kind: "text", id, rev: "1", text: t, by: "", at: "", state: "complete" });
  const view = (items: LineItem[]) => (
    <Conversation head={head} items={items} questions={new Map()} selection={null} facing running={false}
      onSelect={() => {}} onOlder={() => {}} tools={null} banner={null} dock={null} />
  );
  const scroller = () => document.querySelector<HTMLElement>(".apage .scroll")!;

  it("keeps the line being read in place when older messages arrive above", () => {
    const live = ["m6", "m7", "m8", "m9", "m10"].map((i) => msg(i));
    const { rerender } = render(view(live));
    act(() => { scroller().scrollTop = 150; fireEvent.scroll(scroller()); });
    rerender(view([...["m1", "m2", "m3", "m4", "m5"].map((i) => msg(i)), ...live]));
    // m7 was 50 px above the top of the view; five older stops of 100 px now sit above it.
    expect(scroller().scrollTop).toBe(650);
    expect(screen.queryByText("New messages")).toBeNull();
  });

  it("does not carry a remembered position into another host or epoch", () => {
    const items = ["m1", "m2", "m3", "m4", "m5"].map((i) => msg(i));
    const at = (scope: string) => (
      <Conversation scope={scope} head={head} items={items} questions={new Map()} selection={null} facing running={false}
        onSelect={() => {}} onOlder={() => {}} tools={null} banner={null} dock={null} />
    );
    const first = render(at("h\u0000e1"));
    act(() => { scroller().scrollTop = 0; fireEvent.scroll(scroller()); });
    first.unmount();
    render(at("h\u0000e2"));
    expect(scroller().scrollTop).toBe(200);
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
      <Dock agent="Pi" question={null} onShowQuestion={() => {}} onChange={onChange} onResolve={onResolve} onShowSaved={() => {}}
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
      <Dock agent="Pi" question={null} onShowQuestion={() => {}} onChange={() => {}} onResolve={() => {}} onShowSaved={() => {}}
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
      <Dock agent="Pi" question={null} onShowQuestion={() => {}} onChange={() => {}} onResolve={onResolve} onShowSaved={onShowSaved}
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
    const dock = (text: string, conversationId = "c1") => (
      <Dock agent="Pi" question={null} onShowQuestion={() => {}} onChange={() => {}} onResolve={() => {}} onShowSaved={onShowSaved}
        draft={{ conversationId, text, rev: "d4", status: "unsaved", third: true }} conflict={null} />
    );
    const { rerender } = render(dock("Third."));
    // The copy ends after one more letter was typed: it is not this text.
    fireEvent.click(screen.getByText("Copy this one"));
    rerender(dock("Third.x"));
    await act(async () => { copied(); });
    fireEvent.click(screen.getByText("Show the saved versions"));
    expect(onShowSaved).not.toHaveBeenCalled();
    // A confirming press counts for the text it was given for.
    rerender(dock("Third.xy"));
    fireEvent.click(screen.getByText("Show the saved versions"));
    expect(onShowSaved).not.toHaveBeenCalled();
    // And for its conversation.
    rerender(dock("Third.xy", "c2"));
    fireEvent.click(screen.getByText("Show the saved versions"));
    expect(onShowSaved).not.toHaveBeenCalled();
    fireEvent.click(screen.getByText("Press again to drop this one"));
    expect(onShowSaved).toHaveBeenCalledTimes(1);
    vi.unstubAllGlobals();
  });
});

describe("command", () => {
  it("keeps the command's exact text while breaking only between words", () => {
    const cmd = "pnpm vitest run --coverage.include='src/**'  --bail=1\n-- --locale=en";
    const { container } = render(<Command text={cmd} />);
    const pre = container.querySelector("pre")!;
    expect(pre.textContent).toBe(cmd);
    expect([...pre.querySelectorAll(".w")].map((w) => w.textContent)).toContain("--coverage.include='src/**'");
  });
});

describe("history", () => {
  it("says the terminal holds earlier messages when the history is partial", () => {
    const head: ConversationHead = { id: "c9", title: "Job", agent: "Pi", projectName: null, availability: "online", history: "partial", hasOlder: false, loadingOlder: false };
    render(<Conversation head={head} items={[]} questions={new Map()} selection={null} facing running={false}
      onSelect={() => {}} onOlder={() => {}} tools={null} banner={null} dock={null} />);
    expect(document.querySelector(".hist")!.textContent).toBe("Earlier messages are in the terminal.");
  });
});

describe("tool steps stop", () => {
  const edit = (id: string, state: Work["state"]): Work => ({ id, title: `Edit ${id}`, category: "edit", state, input: null, output: null, exitCode: null, startedAt: "", endedAt: "", files: [] });
  it("shows the check mark only when every step is recorded as done", () => {
    const { container } = render(<StepsStop works={[edit("a", "cancelled"), edit("b", "interrupted")]} selection={null} facing onSelect={() => {}} />);
    expect(container.textContent).toContain("2 edits, not finished");
    expect(container.querySelector("svg.ic:not(.chev)")).toBeNull();
    cleanup();
    const done = render(<StepsStop works={[edit("a", "ok"), edit("b", "ok")]} selection={null} facing onSelect={() => {}} />);
    expect(done.container.querySelector("svg.ic:not(.chev)")).not.toBeNull();
  });
});
