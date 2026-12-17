import { Fragment, useState, type ReactNode } from "react";
import { Icon } from "./Icons";

// A command set like a listing, shown exactly. Each line of the command
// starts at the left edge and ends with a return sign, so a new line never
// reads as a wrapped argument; a wrapped argument hangs one step deeper.
// Lines break between arguments, and inside one only when it is longer
// than a line. Tabs, runs of spaces, spaces at a line's ends and characters
// nobody sees (control, zero width, direction, unusual spaces) are marked
// with a visible sign. The signs are drawn by the style sheet; the text
// itself is never changed, so what is shown, what is selected and what
// Copy gives are the record's string.

// Characters that take no room, steer text direction or look like a plain
// space. Written as escapes, so none of them stands in this file itself.
const HIDDEN_CLASS = "[\\u0000-\\u0008\\u000b-\\u001f\\u007f-\\u009f\\u00a0\\u00ad\\u061c\\u115f\\u1160\\u17b4\\u17b5\\u180e\\u2000-\\u200f\\u2028-\\u202f\\u205f-\\u2064\\u2066-\\u206f\\u3000\\u3164\\ufeff\\ufff9-\\ufffb]";
const HIDDEN = new RegExp(HIDDEN_CLASS);

const code = (c: string) => `U+${c.codePointAt(0)!.toString(16).toUpperCase().padStart(4, "0")}`;

/**
 * Text with every tab, run of spaces and hidden character marked; `edges`
 * also marks single spaces. It goes by whole characters: a joiner inside an
 * emoji belongs to the emoji, anywhere else it is shown.
 */
export function visible(text: string, key: string, edges = false): ReactNode[] {
  const out: ReactNode[] = [];
  let plain = "";
  let spaces = "";
  const k = () => `${key}-${out.length}`;
  const flushPlain = () => { if (plain) { out.push(<Fragment key={k()}>{plain}</Fragment>); plain = ""; } };
  const flushSpaces = () => {
    if (!spaces) return;
    if (spaces.length > 1 || edges) out.push(<span key={k()} className="ws sp" data-show={"\u00b7".repeat(spaces.length)} title={`${spaces.length} spaces`}>{spaces}</span>);
    else plain += spaces;
    spaces = "";
  };
  const badge = (c: string) => { flushPlain(); out.push(<span key={k()} className="ws hid" data-show={code(c)} title={code(c)}>{c}</span>); };
  for (const g of graphemes(text)) {
    if (g === " ") { if (!spaces) flushPlain(); spaces += g; continue; }
    flushSpaces();
    if (g === "\t") { flushPlain(); out.push(<span key={k()} className="ws tab" title="Tab">{g}</span>); continue; }
    if (!HIDDEN.test(g) || EMOJI.test(g)) { plain += g; continue; }
    // Hidden characters inside this one are shown one by one, the rest stays text.
    for (const c of Array.from(g)) { if (HIDDEN.test(c)) badge(c); else plain += c; }
  }
  flushSpaces();
  flushPlain();
  return out;
}
const EMOJI = /\p{Extended_Pictographic}/u;

// An argument: quoted parts may hold spaces; plain spaces and tabs part arguments.
const ARG = /(?:'[^'\n]*'?|"[^"\n]*"?|[^ \t\n'"])+/g;

export function commandParts(line: string): { arg: string; space: string }[] {
  const out: { arg: string; space: string }[] = [];
  const lead = /^[ \t]*/.exec(line)![0];
  if (lead) out.push({ arg: "", space: lead });
  let at = lead.length;
  ARG.lastIndex = at;
  for (let m = ARG.exec(line); m; m = ARG.exec(line)) {
    const end = m.index + m[0].length;
    const space = /^[ \t]*/.exec(line.slice(end))![0];
    out.push({ arg: m[0], space });
    at = end + space.length;
    ARG.lastIndex = at;
  }
  if (at < line.length) out.push({ arg: line.slice(at), space: "" });
  return out;
}

// Characters as a person sees them: an emoji with joiners or a letter with
// its accents is one, however many code units it takes.
const graphemes = (t: string): string[] =>
  typeof Intl !== "undefined" && "Segmenter" in Intl
    ? [...new Intl.Segmenter(undefined, { granularity: "grapheme" }).segment(t)].map((x) => x.segment)
    : Array.from(t);

// Openings after "/" only. The last four characters stay together so no
// quote or bracket stands alone, unless that would cut through a space or
// a hidden character: then the argument is not split there at all.
function piece(t: string, key: string): ReactNode {
  const g = graphemes(t);
  const tail = g.length < 6 ? "" : g.slice(-4).join("");
  if (!tail || /\s/.test(tail) || HIDDEN.test(tail)) {
    if (g.length < 6) return <span key={key} className="nb">{visible(t, key)}</span>;
    return <span key={key}>{slashes(t, key)}</span>;
  }
  return (
    <span key={key}>
      {slashes(t.slice(0, t.length - tail.length), key)}
      <span className="nb">{visible(tail, `${key}-e`)}</span>
    </span>
  );
}

// A break may come after each "/"; the parts are marked whole, so a run of spaces is never cut.
function slashes(t: string, key: string): ReactNode {
  const parts = t.split("/");
  return parts.map((p, i) => (
    <span key={i}>{visible(p, `${key}-${i}`)}{i < parts.length - 1 ? <>/<wbr /></> : null}</span>
  ));
}

function Arg({ text, first }: { text: string; first: boolean }) {
  const kind = first ? "prog" : text.startsWith("-") ? "flag" : /^['"]/.test(text) ? "str" : "word";
  const eq = kind === "flag" ? text.indexOf("=") : -1;
  const head = eq > 0 ? text.slice(0, eq + 1) : text;
  const val = eq > 0 ? text.slice(eq + 1) : "";
  const dashes = /^-+[^-]/.exec(head)?.[0] ?? "";
  return (
    <span className={`arg ${kind}`}>
      {dashes && <span className="nb">{visible(dashes, "d")}</span>}
      {head.length > dashes.length && piece(head.slice(dashes.length), "h")}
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

export function Command({ text, label = "Command", copy = true }: { text: string; label?: string; copy?: boolean }) {
  const [said, setSaid] = useState("");
  const lines = text.split("\n");
  const onCopy = () => {
    const done = navigator.clipboard?.writeText(text);
    if (!done) { setSaid("Could not copy."); return; }
    done.then(() => setSaid("Copied the exact command."), () => setSaid("Could not copy."));
  };
  const more = lines.length > 1 ? `, ${lines.length} lines` : "";
  return (
    <div className="cmd">
      <pre tabIndex={0} aria-label={`${label}${more}: ${text}`}>
        {lines.map((l, i) => <Line key={i} line={l} goesOn={i > 0 && /\\\s*$/.test(lines[i - 1]!)} last={i === lines.length - 1} />)}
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
