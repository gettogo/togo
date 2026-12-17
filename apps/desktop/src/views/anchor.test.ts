import { describe, expect, it } from "vitest";
import { atBottom, capture, grewAtEnd, placement, restore, tailOf, type Box } from "./anchor";

// Three messages, 100 px each, one under the other.
const page = (shift = 0, heights = [100, 100, 100]): Box[] => {
  let top = shift;
  return heights.map((h, i) => {
    const b = { id: `m${i + 1}`, top, height: h };
    top += h;
    return b;
  });
};

describe("reading position", () => {
  it("anchors to the first message still in view, with its offset", () => {
    expect(capture(page(), 150)).toEqual({ id: "m2", offset: -50 });
    expect(capture(page(), 0)).toEqual({ id: "m1", offset: 0 });
    expect(capture(page(), 400)).toBeNull();
  });

  it("keeps the same line in place when an older page arrives above", () => {
    const anchor = capture(page(), 150)!;
    // 25 older messages of 80 px now sit above m1.
    const after = page(25 * 80);
    expect(restore(anchor, after)).toBe(25 * 80 + 150);
  });

  it("keeps the same line in place when a narrower window rewraps the text", () => {
    const anchor = capture(page(0, [100, 100, 100]), 230)!;
    expect(anchor).toEqual({ id: "m3", offset: -30 });
    // Each paragraph is now twice as tall.
    expect(restore(anchor, page(0, [200, 200, 200]))).toBe(430);
  });

  it("returns to the same message after a fresh copy on reconnect", () => {
    const anchor = capture(page(), 120)!;
    const fresh = page().map((b) => ({ ...b })); // new objects, same IDs
    expect(restore(anchor, fresh)).toBe(120);
  });

  it("does not guess when the anchored message is gone", () => {
    expect(restore({ id: "gone", offset: 0 }, page())).toBeNull();
  });
});

describe("following", () => {
  it("counts a few pixels short of the end as the bottom", () => {
    expect(atBottom(700, 300, 1000)).toBe(true);
    expect(atBottom(690, 300, 1000)).toBe(true);
    expect(atBottom(600, 300, 1000)).toBe(false);
  });

  it("goes to the end only while following, else stays on the anchor", () => {
    const anchor = { id: "m2", offset: 10 };
    expect(placement(true, anchor, page(), 300, 1200)).toBe(900);
    expect(placement(false, anchor, page(), 300, 1200)).toBe(90);
    expect(placement(false, null, page(), 300, 1200)).toBeNull();
  });

  it("calls growth at the end new, and older pages at the top not", () => {
    const before = tailOf([{ id: "m2", rev: "1", text: "abc" }]);
    expect(grewAtEnd(before, tailOf([{ id: "m1", rev: "1", text: "x" }, { id: "m2", rev: "1", text: "abc" }]))).toBe(false);
    expect(grewAtEnd(before, tailOf([{ id: "m2", rev: "2", text: "abcdef" }]))).toBe(true);
    expect(grewAtEnd(before, tailOf([{ id: "m2", rev: "1", text: "abc" }, { id: "m3" }]))).toBe(true);
  });
});
