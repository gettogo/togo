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

  it("draws every command whole: no character split, every run of spaces marked", () => {
    const seg = new Intl.Segmenter(undefined, { granularity: "grapheme" });
    const commands = [
      "echo 'ab  cd'", "echo ab\u{1F422}abc", "echo 'caf\u0065\u0301  ok' --name=\u{1F469}\u200D\u{1F4BB}",
      "printf 'a\tb' | tr -d '\u200b'  --x=/very/long/path/with/\u{1F44D}\u{1F3FD}", "ls  -la\nrm -rf 'a  b'\u202e", "  lead and trail  ",
    ];
    for (const cmd of commands) {
      const pre = draw(cmd);
      // Put back together from the drawn text, character by character.
      expect(pre.textContent, cmd).toBe(cmd);
      const walker = document.createTreeWalker(pre, NodeFilter.SHOW_TEXT);
      const cuts = new Set<number>();
      let at = 0;
      for (let n = walker.nextNode(); n; n = walker.nextNode()) {
        const t = n.textContent ?? "";
        // No text node holds half of a character made of two code units.
        expect(/[\ud800-\udbff](?![\udc00-\udfff])|(?<![\ud800-\udbff])[\udc00-\udfff]/.test(t), JSON.stringify(t)).toBe(false);
        at += t.length;
        cuts.add(at);
      }
      // Every place the drawing cuts the text lies between characters as a person sees them.
      const bounds = new Set<number>([0]);
      for (const g of seg.segment(cmd)) bounds.add(g.index + g.segment.length);
      for (const c of cuts) expect(bounds.has(c), `${JSON.stringify(cmd)} cut at ${c}`).toBe(true);
      // Every run of two or more spaces is one marked run.
      const runs = (cmd.match(/ {2,}/g) ?? []).map((r) => "\u00b7".repeat(r.length));
      const marked = [...pre.querySelectorAll(".ws.sp")].map((w) => w.getAttribute("data-show")!).filter((d) => d.length > 1);
      expect(marked, cmd).toEqual(runs);
      cleanup();
    }
  });

  it("keeps an emoji with joiners whole and shows a joiner anywhere else", () => {
    const pre = draw("echo \u{1F469}\u200D\u{1F4BB} a\u200Db");
    expect([...pre.querySelectorAll(".ws.hid")].map((w) => w.getAttribute("data-show"))).toEqual(["U+200D"]);
  });
});
