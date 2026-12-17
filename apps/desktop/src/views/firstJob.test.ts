// @vitest-environment jsdom
import { renderHook } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { useFirstJob } from "./firstJob";

describe("the job open at start", () => {
  it("stays open when its question closes and another job starts waiting", () => {
    const { result, rerender } = renderHook(({ first }) => useFirstJob(first), { initialProps: { first: null as string | null } });
    expect(result.current).toBeNull();
    rerender({ first: "a" });
    expect(result.current).toBe("a");
    rerender({ first: "b" });
    expect(result.current).toBe("a");
  });
});
