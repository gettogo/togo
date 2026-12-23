// @vitest-environment jsdom
import { act, cleanup, fireEvent, render } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { List } from "./List";
import type { JobRow } from "./props";

afterEach(() => { cleanup(); vi.unstubAllGlobals(); });

const job: JobRow = { id: "a", title: "Test", agent: "Pi", attention: "working", line: "Work", updatedAt: "2026-12-16T01:00:03Z", waiting: 0 };
const list = (needs: boolean, finding = false, onOpen = () => {}) => (
  <List groups={[{ id: "p", name: "A", mark: null, rows: [needs ? { ...job, attention: "needs", waiting: 1 } : job] }]}
    machine={{ name: "Mac", phase: "following", verifiedAt: null }} openId="a" onFind={() => {}} onFinding={() => {}}
    onOpen={onOpen} find="" finding={finding} now={1} />
);

describe("the list under the keyboard", () => {
  it("animates the new Find field when the previous one is still leaving", () => {
    const fields: Element[] = [];
    const style = document.documentElement.style;
    const animate = Element.prototype.animate;
    try {
      style.setProperty("--m-move", "220ms");
      Element.prototype.animate = function () { fields.push(this); return {} as Animation; };
      const r = render(list(false, true));
      r.rerender(list(false, false));
      expect(r.container.querySelector(".find.ghost")).not.toBeNull();
      r.rerender(list(false, true));
      expect(fields.at(-1)).toBe(r.getByRole("searchbox").parentElement);
    } finally {
      style.removeProperty("--m-move");
      Element.prototype.animate = animate;
    }
  });

  it("keeps the focus on a running job when it moves up to Needs you", () => {
    const r = render(list(false));
    const row = r.container.querySelector<HTMLElement>("[data-row]")!;
    act(() => row.focus());
    r.rerender(list(true));
    expect(document.activeElement?.getAttribute("data-row")).toBe("a");
  });

  it("notices a job that starts to wait even when the order stays the same", () => {
    const seen = new Set<Element>();
    vi.stubGlobal("IntersectionObserver", class { observe(el: Element) { seen.add(el); } disconnect() { seen.clear(); } });
    const r = render(list(false));
    r.rerender(list(true));
    expect(seen.has(r.container.querySelector(".needs")!)).toBe(true);
  });

  it("opens nothing when Return only commits what an input method composed in Find", () => {
    const onOpen = vi.fn();
    const r = render(list(false, true, onOpen));
    const field = r.getByRole("searchbox");
    fireEvent.keyDown(field, { key: "Enter", code: "Enter", keyCode: 229, isComposing: true });
    expect(onOpen).not.toHaveBeenCalled();
  });
});
