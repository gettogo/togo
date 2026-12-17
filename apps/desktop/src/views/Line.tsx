import { useState } from "react";
import { Icon } from "./Icon";
import { NeedsMark } from "./Needs";
import { QuestionStop } from "./Question";
import type { LineItem, MessageState, Question, Selection } from "./props";
import { groupSteps } from "./steps";
import { StepsStop } from "./StepsStop";
import { questionLine, questionWords, runText } from "./words";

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
  /** Asks again for a message whose text could not be read. */
  readonly onRetry?: (messageId: string) => void;
}

// Prompt, work, question and result on one line. Each stop carries its
// message ID in data-anchor, which is what the reading position holds on to.
export function Line({ items, questions, agent, by, selection, facing, running, onSelect, onRetry }: LineProps) {
  const firstPrompt = items[0]?.kind === "prompt" ? items[0].id : null;
  return (
    <ol className={`line${running ? " running" : ""}`}>
      {groupSteps(items).map((u) =>
        u.kind === "steps" ? (
          <li key={u.id} data-anchor={u.id} data-works={u.works.map((w) => w.id).join(" ")} className="st work">
            <StepsStop works={u.works} selection={selection} facing={facing} onSelect={onSelect} />
          </li>
        ) : (
          <li key={u.item.id} data-anchor={u.item.id} className={`st ${u.item.kind}`}>
            <Stop it={u.item} agent={agent} by={by} first={u.item.id === firstPrompt} questions={questions} selection={selection} facing={facing} onSelect={onSelect} onRetry={onRetry} />
          </li>
        ),
      )}
    </ol>
  );
}

function Stop({ it, agent, by, first, questions, selection, facing, onSelect, onRetry }: { it: LineItem; agent: string; by: string; first: boolean; questions: ReadonlyMap<string, Question>; selection: Selection | null; facing: boolean; onSelect: (s: Selection) => void; onRetry?: ((id: string) => void) | undefined }) {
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
      if (it.failed) {
        return (
          <p className="txt">
            <span className="quiet">This message could not be read. </span>
            {onRetry && <button className="hist" onClick={() => onRetry(it.id)}>Try again</button>}
          </p>
        );
      }
      if (!it.pending && lineCount(it.text) > LONG_LINES) return <LongText text={it.text} />;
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
      return null;
    case "question": {
      const q = questions.get(it.requestId);
      if (!q) return <p className="quiet">A question that this window could not read.</p>;
      if (!facing) return <QuestionStop q={q} />;
      const needs = questionWords(q.state).needsYou;
      return (
        <button
          data-request={q.id}
          className={`qline${needs ? " open" : ""}${picked("question", q.id) ? " picked" : ""}`}
          aria-pressed={picked("question", q.id)}
          aria-controls="facing"
          onClick={() => onSelect({ kind: "question", id: q.id })}
        >
          <span className="qh"><NeedsMark on={needs}>{q.question}</NeedsMark></span>
          <small>{questionLine(q)}</small>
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

// Output pasted into a message reads as output, not prose: monospace,
// folded to its last lines until the reader opens all of it.
const LONG_LINES = 30;
const TAIL = 12;
const lineCount = (t: string) => t.split("\n").length;

function LongText({ text }: { text: string }) {
  const [all, setAll] = useState(false);
  const lines = text.split("\n");
  return (
    <div className="longtext">
      <pre className="out mono" tabIndex={0}>{all ? text : lines.slice(-TAIL).join("\n")}</pre>
      <button className="hist older" aria-expanded={all} onClick={() => setAll((a) => !a)}>
        {all ? "Show the last lines only" : `Show all ${lines.length} lines`}
      </button>
    </div>
  );
}
