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
const SPLIT = new RegExp(`(${HIDDEN_CLASS}|\\t| {2,})`);

const code = (c: string) => `U+${c.codePointAt(0)!.toString(16).toUpperCase().padStart(4, "0")}`;

/** Text with every tab, run of spaces and hidden character marked; `edges` also marks single spaces. */
export function visible(text: string, key: string, edges = false): ReactNode[] {
  return text.split(SPLIT).filter((p) => p !== "").map((p, i) => {
    const k = `${key}-${i}`;
    if (p === "\t") return <span key={k} className="ws tab" title="Tab">{p}</span>;
    if (/^ +$/.test(p) && (p.length > 1 || edges)) return <span key={k} className="ws sp" data-show={"·".repeat(p.length)} title={`${p.length} spaces`}>{p}</span>;
    if (HIDDEN.test(p)) return <span key={k} className="ws hid" data-show={code(p)} title={code(p)}>{p}</span>;
    return <Fragment key={k}>{p}</Fragment>;
  });
}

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

// Openings after "/" only; the leading dashes and the first letter, and the
// last four characters, stay together so no quote or bracket stands alone.
function piece(t: string, key: string): ReactNode {
  if (t.length < 6) return <span key={key} className="nb">{visible(t, key)}</span>;
  const parts = t.slice(0, -4).split("/");
  return (
    <span key={key}>
      {parts.map((p, i) => (
        <span key={i}>{visible(p, `${key}-${i}`)}{i < parts.length - 1 ? <>/<wbr /></> : null}</span>
      ))}
      <span className="nb">{visible(t.slice(-4), `${key}-e`)}</span>
    </span>
  );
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
