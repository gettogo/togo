import { Fragment, useState, type ReactNode } from "react";
import { Icon } from "./Icons";

// A command set like a listing, shown exactly. Each line of the command
// starts at the left edge and ends with a return sign, so a new line never
// reads as a wrapped argument; a wrapped argument hangs one step deeper.
// Lines break between arguments, and inside one only when it is longer
// than a line. Tabs, runs of spaces, spaces at a line's ends and every
// character nobody sees (control, zero width, joiners, direction, tags,
// variation selectors, unusual spaces) are marked, inside an emoji too, so
// nothing can hide in a command. The signs are drawn by the style sheet;
// the text itself is never changed, so what is shown, what is selected and
// what Copy gives are the record's string.

// Written as escapes, so none of them stands in this file itself.
const HIDDEN = new RegExp("[\\u0000-\\u0008\\u000b-\\u001f\\u007f-\\u009f\\u00a0\\u00ad\\u034f\\u061c\\u115f\\u1160\\u17b4\\u17b5\\u180b-\\u180f\\u2000-\\u200f\\u2028-\\u202f\\u205f-\\u2064\\u2066-\\u206f\\u3000\\u3164\\ufe00-\\ufe0f\\ufeff\\ufff9-\\ufffb\\u{1d173}-\\u{1d17a}\\u{e0000}-\\u{e007f}\\u{e0100}-\\u{e01ef}]", "u");

/** True for a character that takes no room, steers text or looks like a plain space. */
export const isHidden = (codePoint: string): boolean => HIDDEN.test(codePoint);

const segmenter = typeof Intl !== "undefined" && "Segmenter" in Intl ? new Intl.Segmenter(undefined, { granularity: "grapheme" }) : null;

/** A text as the characters a person sees: an emoji with joiners, or a letter with its accents, is one. */
export const chars = (t: string): string[] => (segmenter ? Array.from(segmenter.segment(t), (s) => s.segment) : Array.from(t));

/**
 * The first n characters of a text (n of 0 or more) or its last -n (n
 * below 0), and the rest, always in whole characters. Every split in this
 * file goes through here.
 */
export function cut(t: string, n: number): [string, string] {
  const c = chars(t);
  const at = n >= 0 ? Math.min(n, c.length) : Math.max(0, c.length + n);
  return [c.slice(0, at).join(""), c.slice(at).join("")];
}

const code = (c: string) => `U+${c.codePointAt(0)!.toString(16).toUpperCase().padStart(4, "0")}`;

/** Text with every tab, run of spaces and hidden character marked; `edges` also marks single spaces. */
export function visible(text: string, key: string, edges = false): ReactNode[] {
  const out: ReactNode[] = [];
  let plain = "";
  let spaces = "";
  const k = () => `${key}-${out.length}`;
  const flushPlain = () => { if (plain) { out.push(<Fragment key={k()}>{plain}</Fragment>); plain = ""; } };
  const flushSpaces = () => {
    if (!spaces) return;
    if (spaces !== " " || edges) { flushPlain(); out.push(<span key={k()} className="ws sp" data-show={"·".repeat(chars(spaces).length)} title="Spaces">{spaces}</span>); }
    else plain += spaces;
    spaces = "";
  };
  for (const g of chars(text)) {
    if (g === " ") { spaces += g; continue; }
    flushSpaces();
    if (g === "\t") { flushPlain(); out.push(<span key={k()} className="ws tab" title="Tab">{g}</span>); continue; }
    // Within a character, each hidden part is shown by itself; the rest stays text.
    for (const p of Array.from(g)) {
      if (!isHidden(p)) { plain += p; continue; }
      flushPlain();
      out.push(<span key={k()} className="ws hid" data-show={code(p)} title={code(p)}>{p}</span>);
    }
  }
  flushSpaces();
  flushPlain();
  return out;
}

/** The lines of a command; a carriage return stays on its line, where it is shown. */
export function commandLines(text: string): string[] {
  const lines: string[] = [];
  let line = "";
  for (const g of chars(text)) {
    if (g === "\n" || g === "\r\n") { lines.push(g === "\r\n" ? `${line}\r` : line); line = ""; }
    else line += g;
  }
  lines.push(line);
  return lines;
}

/** A line's arguments, each with the spaces and tabs after it. Quoted parts may hold spaces. */
export function commandParts(line: string): { arg: string; space: string }[] {
  const out: { arg: string; space: string }[] = [];
  let arg = "";
  let space = "";
  let quote: string | null = null;
  for (const g of chars(line)) {
    if (quote) { arg += g; if (g === quote) quote = null; continue; }
    if (g === " " || g === "\t") { space += g; continue; }
    if (space) { out.push({ arg, space }); arg = ""; space = ""; }
    if (g === "'" || g === "\"") quote = g;
    arg += g;
  }
  if (arg || space) out.push({ arg, space });
  return out;
}

// A break may come after each "/"; the parts are marked whole, so a run of spaces is never cut.
function slashes(t: string, key: string): ReactNode {
  const parts: string[] = [""];
  for (const g of chars(t)) { parts[parts.length - 1] += g; if (g === "/") parts.push(""); }
  return parts.map((p, i) => (p ? <span key={i}>{visible(p, `${key}-${i}`)}{i < parts.length - 1 ? <wbr /> : null}</span> : null));
}

// The last four characters stay together so no quote or bracket stands
// alone, unless that would take in a space or a hidden character.
function piece(t: string, key: string): ReactNode {
  if (chars(t).length < 6) return <span key={key} className="nb">{visible(t, key)}</span>;
  const [front, tail] = cut(t, -4);
  if (chars(tail).some((g) => g === " " || g === "\t" || Array.from(g).some(isHidden))) return <span key={key}>{slashes(t, key)}</span>;
  return <span key={key}>{slashes(front, key)}<span className="nb">{visible(tail, `${key}-e`)}</span></span>;
}

function Arg({ text, first }: { text: string; first: boolean }) {
  const c = chars(text);
  const kind = first ? "prog" : c[0] === "-" ? "flag" : c[0] === "'" || c[0] === "\"" ? "str" : "word";
  const eq = kind === "flag" ? c.indexOf("=") : -1;
  const [head, val] = eq > 0 ? cut(text, eq + 1) : [text, ""];
  // The leading dashes and the character after them stay together.
  const h = chars(head);
  let dashes = 0;
  while (dashes < h.length && h[dashes] === "-") dashes++;
  const [lead, rest] = dashes > 0 && dashes < h.length ? cut(head, dashes + 1) : ["", head];
  return (
    <span className={`arg ${kind}`}>
      {lead && <span className="nb">{visible(lead, "d")}</span>}
      {rest && piece(rest, "h")}
      {val && <><wbr /><span className="val">{piece(val, "v")}</span></>}
    </span>
  );
}

// A line starts a command of its own unless the line before ended with a backslash.
function Line({ line, last, goesOn }: { line: string; last: boolean; goesOn: boolean }) {
  const parts = commandParts(line);
  let firstSeen = goesOn;
  return (
    <span className={`cl${last ? "" : " more"}`}>
      {parts.map((p, i) => {
        const first = !firstSeen && p.arg !== "";
        if (first) firstSeen = true;
        // A single space between two arguments is plain; any other is shown.
        const plain = p.space === " " && i < parts.length - 1 && p.arg !== "";
        return <span key={i}>{p.arg && <Arg text={p.arg} first={first} />}{plain ? " " : visible(p.space, `s${i}`, true)}</span>;
      })}
      {!last && <span className="nl">{"\n"}</span>}
    </span>
  );
}

const endsWithBackslash = (line: string) => {
  const c = chars(line);
  let i = c.length - 1;
  while (i >= 0 && (c[i] === " " || c[i] === "\t")) i--;
  return i >= 0 && c[i] === "\\";
};

export function Command({ text, label = "Command", copy = true }: { text: string; label?: string; copy?: boolean }) {
  const [said, setSaid] = useState("");
  const lines = commandLines(text);
  const onCopy = () => {
    const done = navigator.clipboard?.writeText(text);
    if (!done) { setSaid("Could not copy."); return; }
    done.then(() => setSaid("Copied the exact command."), () => setSaid("Could not copy."));
  };
  const more = lines.length > 1 ? `, ${lines.length} lines` : "";
  return (
    <div className="cmd">
      <pre tabIndex={0} aria-label={`${label}${more}: ${text}`}>
        {lines.map((l, i) => <Line key={i} line={l} goesOn={i > 0 && endsWithBackslash(lines[i - 1]!)} last={i === lines.length - 1} />)}
      </pre>
      {copy && (
        <button tabIndex={0} className="copy" onClick={onCopy} aria-label="Copy the exact command" title="Copy the exact command">
          <Icon name="copy" />
        </button>
      )}
      <span className="sr" role="status">{said}</span>
    </div>
  );
}
