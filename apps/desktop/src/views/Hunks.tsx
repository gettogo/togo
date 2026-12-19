import { useEffect, useMemo, useRef, useState } from "react";
import { rows, type FilePatch, type Row } from "../data/patch";

// The changed lines of one file. A change can run to thousands of lines, so
// only the rows near the window are drawn: every row has one height, the
// block keeps the height of all of them, and the drawn part follows the
// scroll. Lines are not wrapped; the block moves sideways as one and the
// line numbers stay in place.

export const ROW = 21;
const SPARE = 30;

/** What the reader is told in place of lines, when a file has none to show. */
export function withoutLines(f: FilePatch): string | null {
  if (f.state === "binary") return "A binary file. Its contents are not shown.";
  if (f.hunks.length) return null;
  if (f.state === "renamed") return `${f.from ? `Renamed from ${f.from}` : "Renamed"}. ${f.mode ? "Its permissions changed; its lines did not." : "Nothing else changed."}`;
  if (f.state === "mode") return "Only the file's permissions changed.";
  if (f.state === "added") return "An empty file was added.";
  if (f.state === "deleted") return "An empty file was removed.";
  return "No changed lines.";
}

const SIGN = { add: "+", del: "−", context: "" } as const;

// Tabs take up to four columns; the longest line sets how far the block reaches sideways.
function widest(all: readonly Row[]): number {
  let max = 0;
  for (const r of all) {
    if (r.kind === "hunk") continue;
    let n = r.text.length;
    if (r.text.includes("\t")) for (const ch of r.text) if (ch === "\t") n += 3;
    if (n > max) max = n;
  }
  return max;
}

export function Hunks({ file }: { file: FilePatch }) {
  // A change that starts at the file's first line needs no line to say where it starts.
  const all = useMemo(() => rows(file).filter((r) => r.kind !== "hunk" || r.section || !/\+[01](,| )/.test(r.header)), [file]);
  const cols = useMemo(() => widest(all), [all]);
  const digits = useMemo(() => {
    const last = file.hunks[file.hunks.length - 1];
    return String(last ? Math.max(last.oldStart + last.oldCount, last.newStart + last.newCount) : 1).length;
  }, [file]);
  const box = useRef<HTMLDivElement>(null);
  const [span, setSpan] = useState<readonly [number, number]>([0, Math.min(all.length, 2 * SPARE)]);

  useEffect(() => {
    const el = box.current;
    const sc = el?.closest<HTMLElement>(".work-scroll") ?? null;
    if (!el) return;
    let frame = 0;
    const place = () => {
      frame = 0;
      const top = sc ? sc.getBoundingClientRect().top - el.getBoundingClientRect().top : 0;
      const tall = (sc ? sc.clientHeight : 0) || (typeof window === "undefined" ? 0 : window.innerHeight) || 800;
      const a = Math.max(0, Math.floor(top / ROW) - SPARE);
      const b = Math.min(all.length, Math.ceil((top + tall) / ROW) + SPARE);
      setSpan((was) => (was[0] === a && was[1] === b ? was : [a, Math.max(a, b)]));
    };
    const ask = () => { if (!frame) frame = requestAnimationFrame(place); };
    place();
    sc?.addEventListener("scroll", ask, { passive: true });
    const ro = typeof ResizeObserver === "undefined" ? null : new ResizeObserver(ask);
    if (sc) ro?.observe(sc);
    // A file opening or closing above moves this one without a scroll.
    const body = sc?.querySelector(".work-body");
    if (body) ro?.observe(body);
    return () => { sc?.removeEventListener("scroll", ask); ro?.disconnect(); if (frame) cancelAnimationFrame(frame); };
  }, [all]);

  const said = withoutLines(file);
  if (said) return <p className="fr-note">{said}</p>;
  const [a, b] = span;
  return (
    <div className="hunks" ref={box} role="group" aria-label={`Changed lines of ${file.path}`} style={{ ["--digits" as string]: digits }}>
      <div className="hunks-in" style={{ height: all.length * ROW, width: `calc(${cols}ch + var(--gutter) + 3ch + 18px)` }}>
        <div className="hunks-shown" style={{ transform: `translateY(${a * ROW}px)` }}>
          {all.slice(a, b).map((r, i) => <Line r={r} first={a + i === 0} key={a + i} />)}
        </div>
      </div>
    </div>
  );
}

function Line({ r, first }: { r: Row; first: boolean }) {
  if (r.kind === "hunk") {
    const start = /\+(\d+)/.exec(r.header)?.[1];
    return (
      <div className={first ? "dl hk" : "dl hk gap"}>
        <span className="n" />
        <span className="t">{r.section || (start ? `Line ${start}` : "")}</span>
      </div>
    );
  }
  return (
    <div className={`dl${r.kind === "context" ? "" : ` ${r.kind}`}`}>
      <span className="n">{r.kind === "del" ? r.old : r.new}</span>
      <span className="s" aria-label={r.kind === "add" ? "Added" : r.kind === "del" ? "Removed" : undefined}>{SIGN[r.kind]}</span>
      <span className="t">{r.text}{r.noNewline && <i className="eof"> no line end</i>}</span>
    </div>
  );
}
