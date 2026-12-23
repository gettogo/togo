// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { parsePatch } from "../data/patch";
import { samplePatch } from "../data/sample-patches";
import { Hunks, withoutLines } from "./Hunks";
import type { Work } from "./props";
import { FOLDER_WIDE, WorkPane, type Page } from "./Work";

afterEach(cleanup);

const work = (id: string, files: Work["files"], state: Work["state"] = "ok"): Work => ({
  id, title: "Edit", category: "edit", state, input: null, inputKind: null, output: null, exitCode: null,
  startedAt: "2026-01-01T00:00:00Z", endedAt: "2026-01-01T00:00:01Z", files,
});

const pane = (pages: Page[], page: string, patchOf?: (w: string, p: string) => ReturnType<typeof samplePatch> | "reading") =>
  render(<WorkPane job="j" picked={false} pages={pages} page={page} now={0} onPage={() => {}} onFile={() => {}} patchOf={patchOf}
    plate={null} plateRef={{ current: null }} plateKey="" />);

function big(n: number): string {
  const out = ["diff --git a/big.txt b/big.txt", "index 1..2 100644", "--- a/big.txt", "+++ b/big.txt", `@@ -1,0 +1,${n} @@`];
  for (let i = 1; i <= n; i++) out.push(`+line ${i}`);
  return `${out.join("\n")}\n`;
}

describe("changed lines", () => {
  it("draws only the rows near the window of a 5,000 line change", () => {
    const [file] = parsePatch(big(5000));
    const { container } = render(<Hunks file={file!} />);
    const drawn = container.querySelectorAll(".dl").length;
    expect(drawn).toBeGreaterThan(20);
    expect(drawn).toBeLessThan(200);
    expect(container.querySelector<HTMLElement>(".hunks-in")!.style.height).toBe(`${5000 * 21}px`);
  });

  it("draws its rows again when something above it closes without a scroll", async () => {
    let fire: () => void = () => {};
    const seen: Element[] = [];
    vi.stubGlobal("ResizeObserver", class { constructor(cb: () => void) { fire = cb; } observe(el: Element) { seen.push(el); } disconnect() {} });
    const frames: FrameRequestCallback[] = [];
    vi.stubGlobal("requestAnimationFrame", (cb: FrameRequestCallback) => frames.push(cb));
    const next = () => act(() => { fire(); frames.splice(0).forEach((cb) => cb(0)); });
    const [file] = parsePatch(big(5000));
    const { container } = render(<div className="work-scroll"><div className="work-body"><Hunks file={file!} /></div></div>);
    const sc = container.querySelector<HTMLElement>(".work-scroll")!;
    const box = container.querySelector<HTMLElement>(".hunks")!;
    Object.defineProperty(sc, "clientHeight", { value: 420 });
    let top = 60;
    sc.getBoundingClientRect = () => ({ top: 0 }) as DOMRect;
    box.getBoundingClientRect = () => ({ top }) as DOMRect;
    expect(seen).toContain(container.querySelector(".work-body"));
    top = 2200;
    next();
    expect(container.querySelectorAll(".dl")).toHaveLength(0);
    top = 60;
    next();
    expect(container.querySelectorAll(".dl").length).toBeGreaterThan(20);
    vi.unstubAllGlobals();
  });

  it("shows the sign, the number and the text of a line as read", () => {
    const { container } = render(<Hunks file={samplePatch("src/billing/pdf/format.ts")!} />);
    const del = container.querySelector(".dl.del")!;
    expect(del.querySelector(".n")!.textContent).toBe("42");
    expect(del.querySelector(".s")!.textContent).toBe("−");
    expect(del.querySelector(".t")!.textContent).toBe("  const shown = amount.toFixed(2)");
    const add = container.querySelector(".dl.add ~ .dl.add, .dl.del + .dl.add")!;
    expect(add.querySelector(".n")!.textContent).toBe("43");
    expect(container.querySelectorAll(".dl.hk")[0]!.textContent).toBe("export function formatDate(at: Date, locale: string) {");
  });

  it("says in words what has no lines", () => {
    const [bin] = parsePatch("diff --git a/a.png b/a.png\nindex 1..2 100644\nBinary files a/a.png and b/a.png differ\n");
    expect(withoutLines(bin!)).toBe("A binary file. Its contents are not shown.");
    const [ren] = parsePatch("diff --git a/old.ts b/new.ts\nsimilarity index 100%\nrename from old.ts\nrename to new.ts\n");
    expect(withoutLines(ren!)).toBe("Renamed from old.ts. Nothing else changed.");
    const [both] = parsePatch("diff --git a/old.sh b/new.sh\nold mode 100644\nnew mode 100755\nsimilarity index 100%\nrename from old.sh\nrename to new.sh\n");
    expect(both!.state).toBe("renamed");
    expect(withoutLines(both!)).toBe("Renamed from old.sh. Its permissions changed; its lines did not.");
    const [mode] = parsePatch("diff --git a/run.sh b/run.sh\nold mode 100644\nnew mode 100755\n");
    expect(withoutLines(mode!)).toBe("Only the file's permissions changed.");
  });
});

describe("a file in the work pane", () => {
  const f = [{ path: "src/billing/pdf/format.ts", add: 2, del: 1 }, { path: "src/billing/tax/lines.ts", add: 2, del: 2 }];

  it("stays a plain row when the helper offers no lines", () => {
    const { container } = pane([{ kind: "work", work: work("w1", f) }], "w1");
    expect(container.querySelector(".hunks")).toBeNull();
    expect(container.querySelector("button.fr")).toBeNull();
  });

  it("does not announce zero changes when the agent supplied no counts", () => {
    const file = { path: f[0]!.path, add: 0, del: 0 };
    const { container } = pane([{ kind: "work", work: work("w1", [file]) }], "w1", (_w, p) => samplePatch(p));
    expect(container.querySelector(".hunks")).not.toBeNull();
    const row = screen.getByRole("button", { name: `${file.path}. Hide the changed lines` });
    fireEvent.click(row);
    expect(row.getAttribute("aria-label")).toBe(`${file.path}. Show the changed lines`);
  });

  it("opens to its lines and closes again", () => {
    const { container } = pane([{ kind: "work", work: work("w1", f) }], "w1", (_w, p) => samplePatch(p));
    expect(container.querySelector(".hunks")).toBeNull();
    const row = screen.getByRole("button", { name: /format\.ts, 2 added, 1 removed\. Show the changed lines/ });
    expect(row.getAttribute("aria-expanded")).toBe("false");
    fireEvent.click(row);
    expect(row.getAttribute("aria-expanded")).toBe("true");
    expect(container.querySelectorAll(".hunks")).toHaveLength(1);
    expect(container.querySelector(".dl.del .t")!.textContent).toContain("toFixed(2)");
    fireEvent.click(row);
    expect(container.querySelector(".hunks")).toBeNull();
  });

  it("shows a lone file's lines at once", () => {
    const { container } = pane([{ kind: "work", work: work("w1", [f[0]!]) }], "w1", (_w, p) => samplePatch(p));
    expect(container.querySelectorAll(".hunks")).toHaveLength(1);
  });

  it("offers no lines for a change that was not made", () => {
    const { container } = pane([{ kind: "work", work: work("w1", f, "denied") }], "w1", (_w, p) => samplePatch(p));
    expect(container.querySelector("button.fr")).toBeNull();
  });

  it("says so while the lines are being read", () => {
    pane([{ kind: "work", work: work("w1", [f[0]!]) }], "w1", () => "reading");
    expect(screen.getByText("Reading the changed lines.")).toBeTruthy();
  });

  describe("says whose lines they are", () => {
    const only = (_w: string, p: string) => (p === f[0]!.path ? samplePatch(p) : undefined);
    const said = (c: HTMLElement) => [...c.querySelectorAll(".fr-note")].filter((el) => el.textContent === FOLDER_WIDE);
    const before = (c: HTMLElement) => c.querySelector(".hunks")!.previousElementSibling!.textContent;
    const show = () => fireEvent.click(screen.getByRole("button", { name: /format\.ts, 2 added, 1 removed\. Show the changed lines/ }));

    it("above an open file's lines under a step, and not for a file without a change", () => {
      const { container } = pane([{ kind: "work", work: work("w1", f) }], "w1", only);
      expect(said(container)).toHaveLength(0);
      show();
      expect(said(container)).toHaveLength(1);
      expect(before(container)).toBe(FOLDER_WIDE);
      expect(said(container)[0]!.closest("li")!.textContent).toContain("format.ts");
    });

    it("above an open file's lines among the run's changes", () => {
      const works = [work("w1", [f[0]!]), work("w2", [f[1]!])];
      const { container } = pane([{ kind: "changes", works }], "changes", only);
      expect(said(container)).toHaveLength(0);
      show();
      expect(said(container)).toHaveLength(1);
      expect(before(container)).toBe(FOLDER_WIDE);
    });

    it("not while the lines are being read", () => {
      const { container } = pane([{ kind: "work", work: work("w1", [f[0]!]) }], "w1", () => "reading");
      expect(screen.getByText("Reading the changed lines.")).toBeTruthy();
      expect(said(container)).toHaveLength(0);
    });
  });

  it("matches the sample's counts line for line", () => {
    for (const [path, add, del] of [["src/billing/money.ts", 31, 0], ["src/billing/invoices/total.ts", 3, 2], ["src/billing/pdf/format.ts", 2, 1],
      ["src/billing/tax/lines.ts", 2, 2], ["src/billing/invoices/rounding.test.ts", 58, 0]] as const) {
      const p = samplePatch(path)!;
      expect([path, p.add, p.del]).toEqual([path, add, del]);
    }
  });
});
