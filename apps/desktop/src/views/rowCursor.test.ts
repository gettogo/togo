import { describe, expect, it } from "vitest";
import { activeRow, moveRow } from "./rowCursor";

describe("index keyboard", () => {
  const order = ["a", "b", "c"];

  it("moves with the arrow keys and stops at the ends", () => {
    expect(moveRow(order, "a", "ArrowDown")).toBe("b");
    expect(moveRow(order, "c", "ArrowDown")).toBe("c");
    expect(moveRow(order, "b", "ArrowUp")).toBe("a");
    expect(moveRow(order, "a", "ArrowUp")).toBe("find");
    expect(moveRow(order, "b", "Home")).toBe("a");
    expect(moveRow(order, "a", "End")).toBe("c");
    expect(moveRow(order, "a", "x")).toBeNull();
  });

  it("keeps focus on the same job when a new question arrives above it", () => {
    // The reader is on b; a job that now needs them appears at the top.
    expect(activeRow(["new", ...order], "b", "a")).toBe("b");
    // Its neighbours change, but Down still goes to the job below b.
    expect(moveRow(["new", ...order], "b", "ArrowDown")).toBe("c");
  });

  it("falls back to the open job, then the first, when the cursor's row leaves", () => {
    expect(activeRow(["a", "c"], "b", "c")).toBe("c");
    expect(activeRow(["a", "c"], "b", null)).toBe("a");
    expect(activeRow([], "b", null)).toBeNull();
  });
});
