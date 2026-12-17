import { useEffect, useState } from "react";
import { Command } from "./Command";
import { Icon, type IconName } from "./Icons";
import type { Work } from "./props";
import { isFailed, isLive, notFinished, summarize } from "./steps";

// Tool steps on the conversation: one quiet row each, as the page shows
// work. Steps that follow each other share one row, with the files they
// changed listed under it. Choosing a step shows it in the work pane; with
// no pane beside the conversation, it opens in place.

export interface StepsProps {
  readonly works: readonly Work[];
  /** The step the work pane shows, if it is one of these. */
  readonly shown: string | null;
  /** Every step whose changed files the work pane lists now; their files stay folded here. */
  readonly covered: ReadonlySet<string>;
  /** True when the work pane can show a chosen step beside the conversation. */
  readonly paned: boolean;
  readonly onPick: (workId: string) => void;
}

const ICONS: Record<Work["category"], IconName> = {
  read: "file", edit: "diff", write: "diff", search: "search", shell: "term", web: "globe", agent: "hand", other: "step",
};
/** Changed files listed under a row before the rest fold into "more". */
const FILES_SHOWN = 8;

export const iconFor = (w: Work): IconName => ICONS[w.category];

/** The words at the right of a step: counts, or how it stands when it did not simply finish. */
export function stepState(w: Work): { text: string; tone: "" | "bad" | "live" } | null {
  if (isLive(w)) return { text: w.state === "waiting" ? "waiting" : "running", tone: "live" };
  if (isFailed(w)) return { text: w.state === "denied" ? "not allowed" : w.exitCode != null ? `exit ${w.exitCode}` : "failed", tone: "bad" };
  if (notFinished(w)) return { text: "not finished", tone: "" };
  return null;
}

export function Counts({ add, del }: { add: number; del: number }) {
  if (!add && !del) return null;
  return <>{add > 0 && <span className="add">+{add}</span>}{add > 0 && del > 0 && " "}{del > 0 && <span className="del">−{del}</span>}</>;
}

/** The longest directory every path shares, or "" when they share none. */
export function commonDir(paths: readonly string[]): string {
  if (!paths.length) return "";
  const split = paths.map((p) => p.split("/").slice(0, -1));
  const first = split[0]!;
  let n = 0;
  while (n < first.length && split.every((s) => s[n] === first[n])) n++;
  return first.slice(0, n).join("/");
}

export function Steps({ works, shown, covered, paned, onPick }: StepsProps) {
  const [open, setOpen] = useState(false);
  const holds = shown !== null && works.some((w) => w.id === shown);
  // A step chosen from the work pane shows where it sits.
  useEffect(() => { if (holds && works.length > 1) setOpen(true); }, [holds, works.length]);

  const files = works.flatMap((w) => w.files.map((f) => ({ ...f, work: w.id })));
  // A group of changes names the folder they share; a mixed group would read wrong with it.
  const dir = works.length > 1 && works.every((w) => w.files.length) ? commonDir(files.map((f) => f.path)) : "";
  // While the pane lists exactly these files, the row alone stands here, as the chosen one.
  const inPane = paned && files.length > 0 && works.every((w) => !w.files.length || covered.has(w.id));
  const fileRows = files.length > 0 && !inPane && (
    <FileRows files={files} dir={dir} shown={shown} paned={paned} onPick={onPick} />
  );

  if (works.length === 1) {
    const w = works[0]!;
    return (
      <div className="step">
        <StepRow w={w} shown={shown} paned={paned} onPick={onPick} />
        {fileRows}
      </div>
    );
  }
  const sum = summarize(works);
  const live = works.some(isLive);
  return (
    <div className="step">
      <button tabIndex={0} className="step-h" aria-expanded={open} aria-current={inPane ? "true" : undefined} onClick={() => setOpen((o) => !o)}>
        <Icon name={iconFor(works.find((w) => w.files.length) ?? works[0]!)} />
        <span>{sum.text}{dir ? <> in <span className="mono">{dir}</span></> : null}</span>
        <em className={sum.failed ? "bad" : live ? "live" : undefined}>
          {sum.failed > 0 ? `${sum.failed} failed` : live ? "running" : <Counts add={sum.add} del={sum.del} />}
        </em>
        <Icon name={open ? "down" : "right"} />
      </button>
      {open && (
        <ul className="flist" aria-label="Steps">
          {works.map((w) => <li key={w.id}><StepRow w={w} shown={shown} paned={paned} onPick={onPick} /></li>)}
        </ul>
      )}
      {fileRows}
    </div>
  );
}

function StepRow({ w, shown, paned, onPick }: { w: Work; shown: string | null; paned: boolean; onPick: (id: string) => void }) {
  const [inPlace, setInPlace] = useState(false);
  const st = stepState(w);
  const add = w.files.reduce((n, f) => n + f.add, 0);
  const del = w.files.reduce((n, f) => n + f.del, 0);
  const label = (
    <>
      <Icon name={iconFor(w)} />
      <span>{w.title}</span>
      <em className={st?.tone || undefined}>{st ? st.text : <Counts add={add} del={del} />}</em>
    </>
  );
  if (paned) {
    return (
      <button tabIndex={0} className="step-h" data-step={w.id} aria-pressed={shown === w.id} aria-controls="work" onClick={() => onPick(w.id)}>
        {label}
      </button>
    );
  }
  return (
    <>
      <button tabIndex={0} className="step-h" data-step={w.id} aria-expanded={inPlace} onClick={() => setInPlace((o) => !o)}>{label}</button>
      {inPlace && (
        <div className="inplace">
          {w.input && <Command text={w.input} label="Input" />}
          {w.output && <pre tabIndex={0} aria-label="Output, last part">{w.output}</pre>}
          {!w.input && !w.output && !w.files.length && <p className="quiet">Nothing was recorded for this step.</p>}
        </div>
      )}
    </>
  );
}

function FileRows({ files, dir, shown, paned, onPick }: { files: { path: string; add: number; del: number; work: string }[]; dir: string; shown: string | null; paned: boolean; onPick: (id: string) => void }) {
  const [all, setAll] = useState(false);
  const cut = !all && files.length > FILES_SHOWN + 1;
  const list = cut ? files.slice(0, FILES_SHOWN) : files;
  const rel = (p: string) => (dir && p.startsWith(`${dir}/`) ? p.slice(dir.length + 1) : p);
  return (
    <ul className="flist" aria-label="Changed files">
      {list.map((f, i) => {
        const cells = (
          <>
            <span>{rel(f.path)}</span>
            <small className="add">{f.add > 0 ? `+${f.add}` : ""}</small>
            <small className="del">{f.del > 0 ? `−${f.del}` : ""}</small>
          </>
        );
        // Only with the pane beside the conversation does a file lead anywhere.
        return (
          <li key={`${f.work}-${f.path}-${i}`}>
            {paned
              ? <button tabIndex={0} className="frow" title={f.path} aria-pressed={shown === f.work} aria-controls="work" onClick={() => onPick(f.work)}>{cells}</button>
              : <div className="frow" title={f.path}>{cells}</div>}
          </li>
        );
      })}
      {cut && (
        <li><button tabIndex={0} className="frow rest" onClick={() => setAll(true)}>{files.length - FILES_SHOWN} more files</button></li>
      )}
    </ul>
  );
}
