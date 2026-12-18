// @vitest-environment jsdom
import { cleanup, render } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import { blocks, Markdown } from "./Markdown";

afterEach(cleanup);

const draw = (text: string) => render(<Markdown text={text} />).container;

describe("markdown", () => {
  it("draws inline code, emphasis and strong words", () => {
    const c = draw("Uses `Math.round`, **not** *toFixed* or _round_.");
    expect([...c.querySelectorAll("code")].map((x) => x.textContent)).toEqual(["Math.round"]);
    expect(c.querySelector("strong")!.textContent).toBe("not");
    expect([...c.querySelectorAll("em")].map((x) => x.textContent)).toEqual(["toFixed", "round"]);
  });

  it("leaves arithmetic, names with underscores and marks inside code alone", () => {
    const c = draw("2 * 3 * 4 and snake_case_name and `a *b* c`");
    expect(c.querySelector("em")).toBeNull();
    expect(c.querySelector("code")!.textContent).toBe("a *b* c");
    expect(c.textContent).toBe("2 * 3 * 4 and snake_case_name and a *b* c");
  });

  it("shows a link as its words with the address, and nothing to follow", () => {
    const c = draw("See [the docs](https://example.com/x) now.");
    expect(c.querySelector("a")).toBeNull();
    expect(c.querySelector(".link")!.getAttribute("title")).toBe("https://example.com/x");
    expect(c.textContent).toContain("the docs");
  });

  it("keeps markup in a record as text", () => {
    const c = draw("<img src=x onerror=alert(1)> <b>bold</b>");
    expect(c.querySelector("img, b")).toBeNull();
    expect(c.textContent).toBe("<img src=x onerror=alert(1)> <b>bold</b>");
  });

  it("reads lists, headings, quotes and code blocks, also one still being written", () => {
    expect(blocks("Plan:\n- one\n- two\n  more\n\n2. a\n3. b").map((b) => b.kind)).toEqual(["p", "list", "list"]);
    const lists = blocks("- one\n- two\n  more\n\n2. a\n3. b").filter((b) => b.kind === "list");
    expect(lists[0]).toMatchObject({ ordered: false, items: ["one", "two\nmore"] });
    expect(lists[1]).toMatchObject({ ordered: true, start: 2, items: ["a", "b"] });
    expect(blocks("## Done\n> quoted")).toEqual([{ kind: "h", text: "Done" }, { kind: "quote", text: "quoted" }]);
    expect(blocks("```ts\nconst a = 1\n")).toEqual([{ kind: "code", lang: "ts", text: "const a = 1\n" }]);
    const c = draw("```\n**not bold**\n```");
    expect(c.querySelector("pre code")!.textContent).toBe("**not bold**");
    expect(c.querySelector("strong")).toBeNull();
  });

  it("keeps every character that is not a mark", () => {
    const texts = [
      "## C# and F#\nUse `a*b` and **bold**, *em* and _em_.",
      "```sh\n```not the end\necho 'x' # comment\n```\nafter ``` the block",
      "- one: 1 < 2 > 0\n- two & three\n1. first\n2. second\n> quoted *really*",
      "Links [here](https://example.com/a_b) and [there](x.md), 50% off, a_b_c, 2*3*4, tabs\there.",
      "A ~~strike~~ is not a mark here, nor <b>this</b>, nor \\escapes.",
    ];
    // Marks: emphasis and code signs, list and quote markers, heading signs before a space, link brackets, fence lines.
    const strip = (t: string) => t
      .split("\n").filter((l) => !/^ {0,3}(`{3,}|~{3,})[\w+-]*\s*$/.test(l)).join("\n")
      .replace(/^ {0,3}#{1,6}\s+/gm, "").replace(/^ {0,3}(?:[-*+]|\d+[.)]|>)\s?/gm, "")
      .replace(/\[([^\]]+)\]\(([^)]+)\)/g, "$1$2")
      .replace(/[\s*_`]/g, "");
    for (const t of texts) {
      const c = draw(t);
      expect(c.textContent!.replace(/[\s*_`()]/g, ""), t).toBe(strip(t).replace(/[()]/g, ""));
      cleanup();
    }
  });
});
