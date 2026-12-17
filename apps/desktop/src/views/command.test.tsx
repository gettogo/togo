// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { Command } from "./Command";

afterEach(() => { cleanup(); vi.unstubAllGlobals(); });

const draw = (text: string) => render(<Command text={text} />).container.querySelector("pre")!;

describe("an exact command", () => {
  it("keeps the command's exact text and holds each argument together", () => {
    const cmd = "pnpm vitest run --coverage.include='src/**' --bail=1 --testNamePattern 'round(s|ing)? (totals)'";
    const pre = draw(cmd);
    expect(pre.textContent).toBe(cmd);
    const args = [...pre.querySelectorAll(".arg")].map((w) => w.textContent);
    expect(args).toContain("--coverage.include='src/**'");
    expect(args).toContain("'round(s|ing)? (totals)'");
    expect(pre.querySelector(".arg")!.className).toContain("prog");
  });

  it("shows every line of the command as a line of its own, each starting a command", () => {
    const pre = draw("echo one\necho two");
    const lines = [...pre.querySelectorAll(".cl")];
    expect(lines.map((l) => l.textContent)).toEqual(["echo one\n", "echo two"]);
    expect(lines[0]!.classList.contains("more")).toBe(true);
    expect(lines.map((l) => l.querySelector(".arg")!.className)).toEqual(["arg prog", "arg prog"]);
    expect(pre.textContent).toBe("echo one\necho two");
    // A line continued with a backslash goes on with the same command.
    const cont = draw("make \\\n  test");
    expect(cont.querySelectorAll(".cl")[1]!.querySelector(".arg")!.className).toBe("arg word");
  });

  it("marks tabs, runs of spaces, spaces at the ends and characters nobody sees", () => {
    const cmd = " rm  -rf\tdir​/x ‮exe ";
    const pre = draw(cmd);
    expect(pre.textContent).toBe(cmd);
    const shown = [...pre.querySelectorAll(".ws")].map((w) => w.getAttribute("data-show") ?? w.className);
    expect(shown).toEqual(["·", "··", "ws tab", "U+200B", "U+202E", "U+00A0"]);
  });

  it("copies the record's string, the same text that is shown", async () => {
    const writeText = vi.fn(() => Promise.resolve());
    vi.stubGlobal("navigator", { clipboard: { writeText } });
    const cmd = "make  test\tquick\necho done​";
    const pre = draw(cmd);
    await act(async () => { fireEvent.click(screen.getByLabelText("Copy the exact command")); });
    expect(writeText).toHaveBeenCalledWith(cmd);
    expect(pre.textContent).toBe(cmd);
    expect(screen.getByText("Copied the exact command.")).toBeTruthy();
  });
});
