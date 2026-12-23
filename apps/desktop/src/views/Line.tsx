import { useMemo, useState, type ReactNode } from "react";
import { AMark, Icon } from "./Icons";
import { Markdown } from "./Markdown";
import type { LineItem, MessageState, Question } from "./props";
import { groupSteps, type Unit } from "./steps";
import { Steps } from "./StepRows";
import { agoLong, questionStatus, runText } from "./words";

export interface LineProps {
  readonly items: readonly LineItem[];
  readonly questions: ReadonlyMap<string, Question>;
  readonly agent: string;
  /** The step shown in the work pane. */
  readonly shown: string | null;
  /** The steps whose changed files the work pane lists now. */
  readonly covered: ReadonlySet<string>;
  /** True when the work pane can show a step beside the conversation. */
  readonly paned: boolean;
  /** The question the work pane holds at its foot; the line leaves it out. */
  readonly onPlate: ReadonlySet<string>;
  readonly now: number;
  readonly onPick: (workId: string) => void;
  /** Asks again for a message whose text could not be read. */
  readonly onRetry?: (messageId: string) => void;
  /** The first stop drawn; older ones wait above until the reader nears them. */
  readonly from?: number;
}

// What a person asked, what the agent said and did, in order. Each stop
// carries its message ID in data-anchor, which the reading position holds on
// to. The agent's name and the time stand once at the start of each answer.
export function Line({ items, questions, agent, shown, covered, paned, onPlate, now, onPick, onRetry, from = 0 }: LineProps) {
  const units = useMemo(() => groupSteps(items), [items]);
  let speaking = false;
  return (
    <ol className="line">
      {units.map((u, index) => {
        const id = u.kind === "steps" ? u.id : u.item.id;
        const isPrompt = u.kind === "item" && u.item.kind === "prompt";
        const body = u.kind === "steps"
          ? <Steps works={u.works} shown={shown} covered={covered} paned={paned} onPick={onPick} />
          : <Stop it={u.item} agent={agent} questions={questions} onPlate={onPlate} onRetry={onRetry} />;
        let by: ReactNode = null;
        if (isPrompt) speaking = false;
        else if (!speaking && speaks(u)) {
          speaking = true;
          by = <p className="by"><AMark agent={agent} /><b>{agent}</b><small>{agoLong(at(u), now)}</small></p>;
        }
        if (index < from) return null;
        return (
          <li key={id} data-anchor={id} data-works={u.kind === "steps" ? u.works.map((w) => w.id).join(" ") : undefined}>
            {by}
            {body}
          </li>
        );
      })}
    </ol>
  );
}

// The agent's own words and steps open an answer; notices and results do not.
const speaks = (u: Unit) => u.kind === "steps" || (u.item.kind === "text" && !u.item.by);
const at = (u: Unit) => (u.kind === "steps" ? u.works[0]?.startedAt : u.item.kind === "text" ? u.item.at : undefined);

function Stop({ it, agent, questions, onPlate, onRetry }: { it: LineItem; agent: string; questions: ReadonlyMap<string, Question>; onPlate: ReadonlySet<string>; onRetry?: ((id: string) => void) | undefined }): ReactNode {
  switch (it.kind) {
    case "prompt":
      return (
        <>
          <p className="me">
            {it.failed ? <>This message could not be read. {onRetry && <button className="hist" onClick={() => onRetry(it.id)}>Try again</button>}</>
              : it.pending ? "Reading this message…" : it.text}
          </p>
          <State state={it.state} reason={it.reason} />
        </>
      );
    case "text":
      if (it.failed) {
        return (
          <p className="say">
            <span className="quiet">This message could not be read. </span>
            {onRetry && <button tabIndex={0} className="hist" onClick={() => onRetry(it.id)}>Try again</button>}
          </p>
        );
      }
      if (!it.pending && lineCount(it.text) > LONG_LINES && !it.text.includes("```")) return <LongText text={it.text} />;
      return (
        <>
          <div data-writing={it.state === "streaming" && !it.pending || undefined} className={`say${it.state === "withdrawn" ? " gone" : ""}`}>
            {it.by && it.by !== agent && <p className="who">{it.by}</p>}
            {it.pending ? <p className="quiet">Reading this message…</p> : <Markdown text={it.text} />}
          </div>
          <State state={it.state} />
        </>
      );
    case "work":
      return null;
    case "question": {
      if (onPlate.has(it.requestId)) return null;
      const q = questions.get(it.requestId);
      if (!q) return <p className="unread">A question that this window could not read.</p>;
      return (
        <div className="step" data-request={q.id}>
          <p className="step-h"><Icon name="ask" /><span>{q.question}</span><em>{questionStatus(q)}</em></p>
          {q.recorded?.map((answer, i) => <p key={i} className="say notice">{answer}</p>)}
        </div>
      );
    }
    case "result": {
      const ok = it.run.phase === "completed";
      const bad = it.run.phase === "failed";
      return (
        <div className="step">
          <p className="step-h">
            <Icon name={ok ? "check" : bad ? "x" : "step"} />
            <span className={bad ? "bad" : undefined}>{runText(it.run)}</span>
          </p>
          {it.run.reason && <p className="say notice">{it.run.reason}</p>}
        </div>
      );
    }
    case "notice":
      return <p className={`say notice ${it.level}`}>{it.text}</p>;
    case "unreadable":
      return <p className="unread">This message could not be read. It will show again after a refresh.</p>;
  }
}

function State({ state, reason }: { state: MessageState; reason?: string | undefined }) {
  const word =
    state === "queued" ? "Queued" :
    state === "interrupted" ? "Interrupted" :
    state === "withdrawn" ? "Withdrawn" :
    state === "uncertain" ? "Not confirmed" : null;
  return word ? <p className={`tag ${state}`}>{word}{reason && <span>{reason}</span>}</p> : null;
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
      <pre tabIndex={0}>{all ? text : lines.slice(-TAIL).join("\n")}</pre>
      <button tabIndex={0} className="hist" aria-expanded={all} onClick={() => setAll((a) => !a)}>
        {all ? "Show the last lines only" : `Show all ${lines.length} lines`}
      </button>
    </div>
  );
}
