import { useState } from "react";
import { Icon } from "./Icon";
import { QuestionStop } from "./Question";
import type { LineItem, MessageState, Question, Selection, Work } from "./props";
import { questionOutcome, runText } from "./words";

export interface LineProps {
  readonly items: readonly LineItem[];
  readonly questions: ReadonlyMap<string, Question>;
  readonly agent: string;
  /** "OpenCode in Ferry Times", under the first prompt. */
  readonly by: string;
  readonly selection: Selection | null;
  /** True when a facing page can show details; otherwise details open in place. */
  readonly facing: boolean;
  /** The run is still going, so the line continues dotted below the last stop. */
  readonly running: boolean;
  readonly onSelect: (s: Selection) => void;
}

// Prompt, work, question and result on one line. Each stop carries its
// message ID in data-anchor, which is what the reading position holds on to.
export function Line({ items, questions, agent, by, selection, facing, running, onSelect }: LineProps) {
  const firstPrompt = items[0]?.kind === "prompt" ? items[0].id : null;
  return (
    <ol className={`line${running ? " running" : ""}`}>
      {items.map((it) => (
        <li key={it.id} data-anchor={it.id} className={`st ${it.kind}`}>
          <Stop it={it} agent={agent} by={by} first={it.id === firstPrompt} questions={questions} selection={selection} facing={facing} onSelect={onSelect} />
        </li>
      ))}
    </ol>
  );
}

function Stop({ it, agent, by, first, questions, selection, facing, onSelect }: { it: LineItem; agent: string; by: string; first: boolean; questions: ReadonlyMap<string, Question>; selection: Selection | null; facing: boolean; onSelect: (s: Selection) => void }) {
  const picked = (kind: Selection["kind"], id: string) => selection?.kind === kind && selection.id === id;
  switch (it.kind) {
    case "prompt": {
      const H = first ? "h1" : "h2";
      return (
        <>
          <H className={`you${first ? "" : " next"}${it.text.length > 90 ? " long" : ""}`}>{it.text}</H>
          {first && <p className="by">{by}</p>}
          <State state={it.state} />
        </>
      );
    }
    case "text":
      return (
        <>
          <p className={`txt${it.state === "streaming" ? " live" : ""}${it.state === "withdrawn" ? " gone" : ""}`}>
            {it.by && it.by !== agent && <b className="who">{it.by} </b>}
            {it.pending ? <span className="quiet">Reading this message…</span> : it.text}
          </p>
          <State state={it.state} />
        </>
      );
    case "work":
      return <WorkStop w={it.work} picked={picked("work", it.work.id)} facing={facing} onSelect={onSelect} />;
    case "question": {
      const q = questions.get(it.requestId);
      if (!q) return <p className="quiet">A question that this window could not read.</p>;
      if (!facing) return <QuestionStop q={q} />;
      const open = q.state === "open" || q.state === "claimed";
      return (
        <button
          className={`qline${open ? " open" : ""}${picked("question", q.id) ? " picked" : ""}`}
          aria-pressed={picked("question", q.id)}
          aria-controls="facing"
          onClick={() => onSelect({ kind: "question", id: q.id })}
        >
          <span className="qh">{open ? <mark className="hl">{q.question}</mark> : q.question}</span>
          <small>{open ? "Needs you · answer in the terminal" : questionOutcome(q)}</small>
        </button>
      );
    }
    case "result": {
      const body = (
        <>
          {it.run.phase === "completed" && <Icon name="check" />}
          <span>{runText(it.run)}</span>
        </>
      );
      if (!facing) return <p className="note res">{body}</p>;
      return (
        <button
          className={`note res${picked("run", it.run.id) ? " picked" : ""}`}
          aria-pressed={picked("run", it.run.id)}
          aria-controls="facing"
          onClick={() => onSelect({ kind: "run", id: it.run.id })}
        >
          {body}
        </button>
      );
    }
    case "notice":
      return <p className={`notice ${it.level}`}>{it.text}</p>;
    case "unreadable":
      return <p className="quiet unread">This message could not be read. It will show again after a refresh.</p>;
  }
}

function State({ state }: { state: MessageState }) {
  const word =
    state === "queued" ? "Queued" :
    state === "interrupted" ? "Interrupted" :
    state === "withdrawn" ? "Withdrawn" :
    state === "uncertain" ? "Not confirmed" : null;
  return word ? <p className={`tag ${state}`}>{word}</p> : null;
}

function WorkStop({ w, picked, facing, onSelect }: { w: Work; picked: boolean; facing: boolean; onSelect: (s: Selection) => void }) {
  const [open, setOpen] = useState(false);
  const add = w.files.reduce((n, f) => n + f.add, 0);
  const del = w.files.reduce((n, f) => n + f.del, 0);
  const live = w.state === "running" || w.state === "waiting";
  const failed = w.state === "failed" || w.state === "denied";
  const summary = (
    <>
      {w.state === "ok" && <Icon name="check" />}
      <span>{w.title}</span>
      {w.files.length > 0 && (
        <span className="cnt"> <b className="add">+{add}</b>{del > 0 && <> <b className="del">−{del}</b></>}</span>
      )}
      {failed && <span className="bad"> · {w.state === "denied" ? "not allowed" : w.exitCode != null ? `exit ${w.exitCode}` : "failed"}</span>}
    </>
  );
  if (facing) {
    return (
      <button
        className={`note${live ? " live" : ""}${picked ? " picked" : ""}`}
        aria-pressed={picked}
        aria-controls="facing"
        onClick={() => onSelect({ kind: "work", id: w.id })}
      >
        {summary}
      </button>
    );
  }
  // No facing page in Focus or a narrow window: the output opens in place.
  return (
    <>
      <button className={`note${live ? " live" : ""}`} aria-expanded={open} onClick={() => setOpen((o) => !o)}>
        {summary}
        <Icon name={open ? "down" : "right"} className="chev" />
      </button>
      {open && (
        <div className="inplace">
          {w.input && <pre className="cmd mono">{w.input}</pre>}
          {w.output && <pre className="out mono">{w.output}</pre>}
          {w.files.length > 0 && (
            <ul className="files mono">
              {w.files.map((f) => <li key={f.path}>{f.path}</li>)}
            </ul>
          )}
          {!w.input && !w.output && !w.files.length && <p className="quiet">Nothing was recorded for this step.</p>}
        </div>
      )}
    </>
  );
}
