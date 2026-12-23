// @vitest-environment jsdom
import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { Failed } from "./Failed";

afterEach(cleanup);

function Broken(): never { throw new TypeError("no such thing"); }

it("says what failed in place of an empty window", () => {
  const quiet = vi.spyOn(console, "error").mockImplementation(() => {});
  render(<Failed><Broken /></Failed>);
  expect(screen.getByRole("alert").textContent).toContain("This window could not draw itself");
  expect(screen.getByText("TypeError: no such thing")).toBeTruthy();
  expect(screen.getByRole("button", { name: "Load again" })).toBeTruthy();
  quiet.mockRestore();
});

it("draws its children when nothing fails", () => {
  render(<Failed><p>fine</p></Failed>);
  expect(screen.getByText("fine")).toBeTruthy();
});
