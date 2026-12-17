import { useEffect, useState } from "react";
import { Command } from "./Command";
import { Icon } from "./Icon";
import type { Selection, Work } from "./props";
import { isFailed, isLive, notFinished, summarize } from "./steps";

// Tool steps on the line: one quiet line, as the page shows work. Several
// steps in a row share that line and open into a short list.

export function StepsStop({ works, selection, facing, onSelect }: { works: readonly Work[]; selection: Selection | null; facing: boolean; onSelect: (s: Selection) => void }) {
  const picked = selection?.kind === "work" && works.some((w) => w.id === selection.id);
  const [open, setOpen] = useState(false);
  // A step chosen elsewhere, on the facing page, shows where it sits.
  useEffect(() => { if (picked && works.length > 1) setOpen(true); }, [picked, works.length]);

  if (works.length === 1) return <Step w={works[0]!} selection={selection} facing={facing} onSelect={onSelect} />;
  const sum = summarize(works);
  return (
    <>
      <button className={`note${sum.live ? " live" : ""}${picked && !open ? " picked" : ""}`} aria-expanded={open} onClick={() => setOpen((o) => !o)}>
        {sum.done && <Icon name="check" />}
        <span>{sum.text}</span>
        <Counts add={sum.add} del={sum.del} />
        {sum.failed > 0 && <span className="bad"> · {sum.failed} failed</span>}
        <Icon name={open ? "down" : "right"} className="chev" />
      </button>
      {open && (
        <ul className="steps">
          {works.map((w) => (
            <li key={w.id}><Step w={w} selection={selection} facing={facing} onSelect={onSelect} /></li>
          ))}
        </ul>
      )}
    </>
  );
}

export function Counts({ add, del }: { add: number; del: number }) {
  if (!add && !del) return null;
  return <span className="cnt"> <b className="add">+{add}</b>{del > 0 && <> <b className="del">−{del}</b></>}</span>;
}

export function StepLabel({ w }: { w: Work }) {
  const failed = isFailed(w);
  return (
    <>
      {w.state === "ok" && <Icon name="check" />}
      <span>{w.title}</span>
      <Counts add={w.files.reduce((n, f) => n + f.add, 0)} del={w.files.reduce((n, f) => n + f.del, 0)} />
      {isLive(w) && <span className="quiet"> · {w.state === "waiting" ? "waiting" : "running"}</span>}
      {notFinished(w) && <span className="quiet"> · not finished</span>}
      {failed && <span className="bad"> · {w.state === "denied" ? "not allowed" : w.exitCode != null ? `exit ${w.exitCode}` : "failed"}</span>}
    </>
  );
}

function Step({ w, selection, facing, onSelect }: { w: Work; selection: Selection | null; facing: boolean; onSelect: (s: Selection) => void }) {
  const [open, setOpen] = useState(false);
  const picked = selection?.kind === "work" && selection.id === w.id;
  const live = w.state === "running" || w.state === "waiting";
  if (facing) {
    return (
      <button className={`note${live ? " live" : ""}${picked ? " picked" : ""}`} aria-pressed={picked} aria-controls="facing" data-step={w.id} onClick={() => onSelect({ kind: "work", id: w.id })}>
        <StepLabel w={w} />
      </button>
    );
  }
  // No facing page in Focus: the output opens in place.
  return (
    <>
      <button className={`note${live ? " live" : ""}`} aria-expanded={open} data-step={w.id} onClick={() => setOpen((o) => !o)}>
        <StepLabel w={w} />
        <Icon name={open ? "down" : "right"} className="chev" />
      </button>
      {open && (
        <div className="inplace">
          {w.input && <Command text={w.input} />}
          {w.output && <pre className="out mono">{w.output}</pre>}
          {w.files.length > 0 && (
            <ul className="files mono">{w.files.map((f) => <li key={f.path}>{f.path}</li>)}</ul>
          )}
          {!w.input && !w.output && !w.files.length && <p className="quiet">Nothing was recorded for this step.</p>}
        </div>
      )}
    </>
  );
}
