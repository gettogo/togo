// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { Command, cut, isHidden } from "./Command";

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

  it("marks every hidden character, inside an emoji too, and keeps a sign of two units whole", () => {
    const pre = draw("echo \u{1F469}\u200D\u{1F4BB} a\u200Db --\u{1F422}hello \u{1F3F4}\u{E0067}\u{E007F}");
    expect([...pre.querySelectorAll(".ws.hid")].map((w) => w.getAttribute("data-show"))).toEqual(["U+200D", "U+200D", "U+E0067", "U+E007F"]);
    expect(pre.querySelector(".arg.flag .nb")!.textContent).toBe("--\u{1F422}");
  });

  it("draws a thousand made-up commands exactly, with a mark for every hidden character", () => {
    // A fixed seed, so every run draws the same commands.
    let seed = 20261217;
    const next = () => { seed = (seed * 1103515245 + 12345) >>> 0; return seed / 2 ** 32; };
    const pool = [
      "a", "b", "z", "Q", "7", " ", "  ", "   ", "\t", "-", "--", "/", "'", "\"", "=", ".", "\\", "\n", "\r\n",
      "e\u0301", "\u00e9", "n\u0303\u0301", "\u{1F422}", "\u{1F469}\u200D\u{1F4BB}", "\u{1F44D}\u{1F3FD}", "\u{1F3F3}\uFE0F\u200D\u{1F308}",
      "\u200D", "\u200B", "\u202E", "\u2066", "\u2069", "\u061C", "\u00A0", "\u0007", "\uFEFF", "\uFE0F", "\u{E0041}", "\u{E007F}", "\u{1F3F4}\u{E0067}\u{E0062}\u{E007F}",
    ];
    const hiddenIn = (t: string) => Array.from(t).filter((p) => isHidden(p)).length;
    const lone = /[\ud800-\udbff](?![\udc00-\udfff])|(?<![\ud800-\udbff])[\udc00-\udfff]/;
    for (let n = 0; n < 1000; n++) {
      let cmd = "";
      const len = 1 + Math.floor(next() * 24);
      for (let i = 0; i < len; i++) cmd += pool[Math.floor(next() * pool.length)];
      const pre = draw(cmd);
      // What is drawn, put back together, is the command.
      expect(pre.textContent, JSON.stringify(cmd)).toBe(cmd);
      // No text node holds a lone half of a sign made of two code units.
      const walker = document.createTreeWalker(pre, NodeFilter.SHOW_TEXT);
      for (let t = walker.nextNode(); t; t = walker.nextNode()) expect(lone.test(t.textContent ?? ""), JSON.stringify(cmd)).toBe(false);
      // One mark for every hidden character.
      expect(pre.querySelectorAll(".ws.hid").length, JSON.stringify(cmd)).toBe(hiddenIn(cmd));
      cleanup();
    }
  });
});

describe("whole characters", () => {
  it("takes the first or last characters as a person sees them", () => {
    expect(cut("--\u{1F422}hello", 3)).toEqual(["--\u{1F422}", "hello"]);
    expect(cut("cafe\u0301s", -2)).toEqual(["caf", "e\u0301s"]);
    expect(cut("\u{1F469}\u200D\u{1F4BB}ab", 1)).toEqual(["\u{1F469}\u200D\u{1F4BB}", "ab"]);
  });
});
