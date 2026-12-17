import { useState, type ReactNode } from "react";
import { Icon } from "./Icons";

// A command set like a listing. Lines break between arguments; inside an
// argument only when it is longer than a whole line: after "=", then at a
// space, then after "/". A continued argument hangs one step deeper. The
// text itself is never changed, so selecting it gives exactly the command,
// and the copy button copies the record's string.

const ARG = /(?:'[^']*'?|"[^"]*"?|[^\s'"])+/g;

export function commandParts(text: string): { arg: string; space: string }[] {
  const out: { arg: string; space: string }[] = [];
  let at = 0;
  const lead = /^\s*/.exec(text)![0];
  if (lead) out.push({ arg: "", space: lead });
  at = lead.length;
  ARG.lastIndex = at;
  for (let m = ARG.exec(text); m; m = ARG.exec(text)) {
    const end = m.index + m[0].length;
    const space = /^\s*/.exec(text.slice(end))![0];
    out.push({ arg: m[0], space });
    at = end + space.length;
    ARG.lastIndex = at;
  }
  if (at < text.length) out.push({ arg: text.slice(at), space: "" });
  return out;
}

// Openings after "/" only; the leading dashes and the first letter, and the
// last four characters, stay together so no quote or bracket stands alone.
function piece(t: string, key: string): ReactNode {
  if (t.length < 6) return <span key={key} className="nb">{t}</span>;
  const head = t.slice(0, -4);
  const parts = head.split("/");
  return (
    <span key={key}>
      {parts.map((p, i) => (
        <span key={i}>{p}{i < parts.length - 1 ? <>/<wbr /></> : null}</span>
      ))}
      <span className="nb">{t.slice(-4)}</span>
    </span>
  );
}

function Arg({ text, first }: { text: string; first: boolean }) {
  const kind = first ? "prog" : text.startsWith("-") ? "flag" : /^['"]/.test(text) ? "str" : "word";
  const eq = kind === "flag" ? text.indexOf("=") : -1;
  const head = eq > 0 ? text.slice(0, eq + 1) : text;
  const val = eq > 0 ? text.slice(eq + 1) : "";
  const dashes = /^-+./.exec(head)?.[0] ?? "";
  return (
    <span className={`arg ${kind}`}>
      {dashes && <span className="nb">{dashes}</span>}
      {head.length > dashes.length && piece(head.slice(dashes.length), "h")}
      {val && <><wbr /><span className="val">{piece(val, "v")}</span></>}
    </span>
  );
}

export function Command({ text, label = "Command", copy = true }: { text: string; label?: string; copy?: boolean }) {
  const [said, setSaid] = useState("");
  const parts = commandParts(text);
  const onCopy = () => {
    const done = navigator.clipboard?.writeText(text);
    if (!done) { setSaid("Could not copy."); return; }
    done.then(() => setSaid("Copied the exact command."), () => setSaid("Could not copy."));
  };
  let firstSeen = false;
  return (
    <div className="cmd">
      <pre tabIndex={0} aria-label={`${label}: ${text}`}>
        {parts.map((p, i) => {
          const first = !firstSeen && p.arg !== "";
          if (first) firstSeen = true;
          return <span key={i}>{p.arg && <Arg text={p.arg} first={first} />}{p.space}</span>;
        })}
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
