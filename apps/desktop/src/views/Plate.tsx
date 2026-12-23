import type { Answer } from "../seam/types";
import { forwardRef, useEffect, useLayoutEffect, useRef, useState, type Ref } from "react";
import type { Rule } from "./answerGuard";
import { ReplyFields, TypedReply, useReplyFields, type Editor } from "./ReplyFields";
import { inspectionNotes } from "../data/inspection";
import { Command } from "./Command";
import { Icon } from "./Icons";
import type { FormField, Question, Work } from "./props";
import { Spring } from "./spring";
import { isLive, isRunning } from "./steps";
import { StandInChoices, standIn } from "./StandIn";
import { stepState } from "./StepRows";
import { useAnswerShield, type ShieldOptions } from "./useAnswerShield";
import { choiceWords, givenWords, lasting, questionStatus, questionWords } from "./words";

// The question at the foot of the pane offers only answers the helper can
// take here. Once the command it allowed has run, it folds into one row
// that leads to that run.

export interface PlateProps {
  readonly q: Question;
  /** The step that ran this question's command, found by its exact text after the question. */
  readonly run: Work | null;
  /** True when the question arrived while the conversation was open; it then slides in. */
  readonly arrive: boolean;
  /** True when it stands at the work pane's foot, false at the conversation's. */
  readonly inPane: boolean;
  readonly now: number;
  readonly onShowStep: (workId: string) => void;
  /** Further questions of the job still pending; each can be opened. */
  readonly others?: readonly Question[];
  /** The stream the window reads; the same question on a new stream is a new question. */
  readonly stream?: string | null;
  /** Sends one answer for a press the guard let through; absent where this window cannot answer. */
  readonly onAnswer?: (shown: { stream: string | null; requestId: string; rev: string }, choiceId: string | Answer) => void;
}

const RESPONSE = 0.5;
const NO_RULES: ReadonlySet<Rule> = new Set();

/** Folded: nothing is pending any more, and nothing it started is still running. */
export const isFolded = (q: Question, run: Work | null): boolean => !questionWords(q.state).pending && !(run && isLive(run));

export const Plate = forwardRef(function Plate({ q, run, arrive, inPane, now, onShowStep, others = [], stream = null, onAnswer }: PlateProps, ref: Ref<HTMLElement>) {
  const el = useRef<HTMLElement | null>(null);
  const folded = isFolded(q, run);
  const titleId = `ask-${q.id}`;

  // Arrival. In the pane it rises out of the foot over the work; at the
  // conversation's foot it opens from nothing while its words rise, so the
  // conversation gives up its room frame by frame instead of all at once.
  // A second question can turn the spring around at any point.
  const slide = useRef<Spring | null>(null);
  useLayoutEffect(() => {
    const node = el.current;
    if (!node || !arrive) return;
    const full = node.offsetHeight;
    const inner = node.firstElementChild as HTMLElement | null;
    const s = inPane
      ? new Spring(full + 24, (y) => { node.style.transform = y > 0.5 ? `translateY(${y}px)` : ""; }, RESPONSE)
      : new Spring(0, (h) => {
        node.style.height = h < full - 0.5 ? `${Math.max(0, h)}px` : "";
        if (inner) inner.style.transform = h < full - 0.5 ? `translateY(${full - h}px)` : "";
      }, RESPONSE);
    slide.current = s;
    s.set(inPane ? full + 24 : 0);
    s.to(inPane ? 0 : full);
    return () => { s.stop(); node.style.transform = ""; node.style.height = ""; if (inner) inner.style.transform = ""; };
  }, [arrive, q.id, inPane]);

  // Folding: the height follows from what it was to the one row. The last
  // height is kept as it changes, so the fold measures only once, when it comes.
  const lastH = useRef(0);
  const wasFolded = useRef(folded);
  const fold = useRef<Spring | null>(null);
  useEffect(() => {
    const node = el.current;
    if (!node || typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(() => { if (!fold.current || fold.current.resting) lastH.current = node.offsetHeight; });
    ro.observe(node);
    return () => ro.disconnect();
  }, [folded]);
  useLayoutEffect(() => {
    const node = el.current;
    const h0 = lastH.current;
    if (!node || wasFolded.current === folded) return;
    wasFolded.current = folded;
    node.style.height = "";
    const h1 = node.getBoundingClientRect().height;
    if (!h0 || Math.abs(h0 - h1) < 1) return;
    fold.current?.stop();
    const s = new Spring(h0, (h) => { node.style.height = `${h}px`; }, RESPONSE, () => { node.style.height = ""; lastH.current = node.offsetHeight; });
    fold.current = s;
    s.set(h0);
    s.to(h1);
  }, [folded]);
  useEffect(() => () => fold.current?.stop(), []);

  // A press counts only when it went down after the question came to rest
  // and after its first 550 ms; see useAnswerShield. Everything the plate
  // draws is its signature: any change makes it a new question.
  const sample = import.meta.env.MODE === "sample" ? standIn() : null;
  const editor = useReplyFields(q);
  const shield: ShieldOptions = {
    request: q.id,
    signature: JSON.stringify([q, others.map((o) => [o.id, o.rev, o.question, o.state]), stream]),
    busy: () => !!(slide.current && !slide.current.resting) || !!(fold.current && !fold.current.resting),
    off: sample?.off ?? NO_RULES,
    approving: sample?.approving ?? null,
    ...(sample ? { onAnswer: (choice: string, via: "pointer" | "key" | "activation") => sample.answer(q.id, choice, via), report: sample.report }
      // The guard lets one press through; the choice must still be one this window may send.
      : onAnswer ? { onAnswer: (choice: string) => {
          const answer = editor.answer(choice);
          if (q.answerable && answer) onAnswer({ stream, requestId: q.id, rev: q.rev }, answer);
        } } : {}),
  };
  // The sample answers every choice with its stand-in; the app only what the record allows.
  const pick: readonly string[] | null = q.state !== "open" ? null : sample ? q.choices.map((c) => c.id) : onAnswer && q.answerable ? q.answerable : null;
  // Reset the decision and its scroll position. Keep the buttons mounted:
  // WebKit must deliver the previous press's trailing click to the shield.
  useLayoutEffect(() => {
    if (el.current) el.current.scrollTop = 0;
  }, [stream, q.id, q.rev]);
  useAnswerShield(el, shield);

  const setRef = (n: HTMLElement | null) => {
    el.current = n;
    if (typeof ref === "function") ref(n);
    else if (ref) (ref as { current: HTMLElement | null }).current = n;
  };

  if (folded) {
    return (
      <section ref={setRef} className="plate folded" tabIndex={-1} aria-labelledby={titleId} data-request={q.id}>
        <Settled q={q} run={run} titleId={titleId} onShowStep={onShowStep} />
      </section>
    );
  }

  const words = questionWords(q.state);
  const allowed = q.state === "answered" && q.outcome?.decision === "allowed";
  return (
    <section ref={setRef} className="plate" tabIndex={0} role="group" aria-labelledby={titleId} aria-describedby={`${titleId}-at`} data-request={q.id}>
      <div className="plate-in">
        <h2 id={titleId}>{q.question}</h2>
        {q.state !== "open" && (
          <p className="slot">{allowed ? "Allowed" : questionStatus(q)}{words.how && q.state === "uncertain" ? `. ${words.how}` : ""}</p>
        )}
        <Details key={JSON.stringify([stream, q.id, q.rev])} q={q} runningFor={run && isRunning(run) ? lasting(run.startedAt, null, now) : null} atId={`${titleId}-at`} pick={pick} editor={editor} />
        {pick && !listed(q) && (sample ? <StandInChoices q={q} pick={pick} /> : <AnswerKeys q={q} pick={pick} />)}
        {others.length > 0 && <Others qs={others} />}
      </div>
    </section>
  );
});

/** Where a question points: the project for a command or a choice, the file or address itself otherwise. */
export function whereOf(q: Question): { icon: "folder" | "file" | "globe"; text: string } | null {
  if (q.action.source) return q.action.command ? { icon: "folder", text: q.action.target } : null;
  const k = q.action.kind;
  if (k === "command" || k === "question") { const t = q.projectName ?? q.action.target; return t ? { icon: "folder", text: t } : null; }
  if (!q.action.target) return null;
  return { icon: k === "web" || /^https?:/.test(q.action.target) ? "globe" : "file", text: q.action.target };
}

/** The answers of a question that shows no list of its own: one button each, in the record's order. */
function AnswerKeys({ q, pick }: { q: Question; pick: readonly string[] }) {
  const choices = q.choices.filter((c) => pick.includes(c.id));
  if (choices.length === 0) return null;
  return (
    <div className="keys">
      {choices.map((c) => (
        // No transform on press: the guard reads a pressed button that changes shape as one that moves.
        <button key={c.id} type="button" tabIndex={0} className="btn" style={{ transform: "none" }} data-choice={c.id}>{choiceWords(c)}</button>
      ))}
    </div>
  );
}

/** A question whose choices stand as a list of their own, not beside a command or a form. */
const listed = (q: Question): boolean => !q.action.command && !q.form && q.choices.length > 0;

// Keep a short pair in the sentence. Longer options keep their own lines
// without the numbers and dividers used by the interactive list.
function TerminalAnswer({ q }: { q: Question }) {
  const choices = listed(q) ? q.choices : [];
  const [a, b] = choices;
  const pair = choices.length === 2 && a && b && [a, b].every((c) => /^[\p{L}\p{N}]{1,16}$/u.test(choiceWords(c)));
  const instruction = q.form || q.fields ? "Fill out the form" : pair ? <>Choose {a.label} or {b.label}</> : "Answer";
  return (
    <div className="terminal-choices">
      {!q.unanswerable && <>
        <p>{instruction} in the <strong>terminal on {q.machine}</strong>.</p>
        <p>{q.agent ? `Togo can’t send this answer to ${q.agent}.` : "Togo can’t send this answer."}</p>
      </>}
      {!pair && choices.length > 0 && <ul aria-label="Choices">{choices.map((c) => <li key={c.id}>{choiceWords(c)}</li>)}</ul>}
    </div>
  );
}

// What a question holds, the same for the one that stands open and for the others:
// the exact command or every choice, where it points and where to answer.
function Details({ q, runningFor, atId, pick = null, editor }: { editor?: Editor; q: Question; runningFor: string | null; atId?: string; pick?: readonly string[] | null }) {
  const where = whereOf(q);
  const notes = inspectionNotes(q.action);
  if (q.unanswerable) notes.push(q.unanswerable);
  const inspected = q.action.source && q.action.source !== "missing";
  const terminal = q.state === "open" && !pick && !q.answerable && !q.given;
  return (
    <>
      {notes.length > 0 && <p className="inspection-notes">{notes.join(" ")}</p>}
      {inspected && !q.action.command && <Command text={q.action.target} label="Request text" />}
      {q.action.command ? (
        q.action.source !== "missing" && <Command text={q.action.command} label="Command" />
      ) : q.fields && (!editor || q.fields.some((f) => f.secret)) ? (
        <ul className="field-list">{q.fields.map((f) => <li key={f.id}>{f.prompt}</li>)}</ul>
      ) : q.fields && editor ? (
        <ReplyFields editor={editor} enabled={!!pick} />
      ) : q.form ? (
        <Form fields={q.form} />
      ) : (
        !terminal && q.choices.length > 0 && (
          <ol className="choices" aria-label="Choices">
            {q.choices.map((c) => (
              // Where the window can answer, the line itself is the control; no second row of buttons repeats it.
              <li key={c.id}>{pick?.includes(c.id) && c.acceptsText && editor
                ? <TypedReply id={c.id} label={choiceWords(c)} editor={editor} />
                : pick?.includes(c.id) ? <button type="button" tabIndex={0} className="pick" data-choice={c.id}>{choiceWords(c)}</button> : choiceWords(c)}</li>
            ))}
          </ol>
        )
      )}
      {terminal && <div id={atId}><TerminalAnswer q={q} /></div>}
      {runningFor !== null ? (
        <p className="running">
          <i className="spin" aria-hidden="true" />
          <b>Running</b>
          <span>{runningFor}</span>
        </p>
      ) : (
        <div className="keys" id={terminal ? undefined : atId}>
          {where && <span className="where"><Icon name={where.icon} /><span>{where.text}</span></span>}
          {q.state === "open" && q.given && <span className="given" role="status">{givenWords(q)}</span>}
          {q.state === "open" && !pick && !terminal && !(q.given && q.given.phase !== "refused") && (
            <span className="answer-at"><Icon name="term" />{q.form ? "Fill out the form" : "Answer"} in the terminal on {q.machine}</span>
          )}
        </div>
      )}
    </>
  );
}

// A form's questions as the conversation recorded them, to read: each with
// what it offers. This window does not fill forms in.
function Form({ fields }: { fields: readonly FormField[] }) {
  return (
    <div className="form">
      <p className="form-note">A form with {fields.length} questions.</p>
      <ul aria-label="Questions of the form">
        {fields.map((f) => {
          const offers = [...f.options, ...(f.allowText ? [f.options.length ? "or your own words" : "Your own words"] : [])];
          return (
            <li key={f.id}>
              {f.header && <small>{f.header}</small>}
              <span>{f.prompt}</span>
              {offers.length > 0 && <em>{offers.join(f.multi ? ", " : " · ")}{f.multi ? ", any of them" : ""}</em>}
            </li>
          );
        })}
      </ul>
    </div>
  );
}

// Further questions of the same job: each one a row that opens to all it holds.
function Others({ qs }: { qs: readonly Question[] }) {
  const [open, setOpen] = useState<ReadonlySet<string>>(new Set());
  return (
    <ul className="others" aria-label={qs.length === 1 ? "1 more question" : `${qs.length} more questions`}>
      {qs.map((o) => {
        const on = open.has(o.id);
        return (
          <li key={o.id} data-request={o.id}>
            <button tabIndex={0} className="other" aria-expanded={on} onClick={() => setOpen((s) => { const n = new Set(s); if (on) n.delete(o.id); else n.add(o.id); return n; })}>
              <Icon name={on ? "down" : "right"} />
              <span>{o.question}</span>
              <em>{questionStatus(o)}</em>
            </button>
            {on && <div className="other-in"><Details q={o} runningFor={null} /></div>}
          </li>
        );
      })}
    </ul>
  );
}

function Settled({ q, run, titleId, onShowStep }: { q: Question; run: Work | null; titleId: string; onShowStep: (id: string) => void }) {
  if (run) {
    const st = stepState(run);
    const ok = run.state === "ok";
    const took = lasting(run.startedAt, run.endedAt);
    return (
      <button tabIndex={0} className="settled" onClick={() => onShowStep(run.id)} aria-describedby={`${titleId}-q`}>
        <Icon name={ok ? "check" : st?.tone === "bad" ? "x" : "step"} className={ok ? "ok" : st?.tone === "bad" ? "no" : undefined} />
        <b id={titleId}>{run.title}</b>
        <span>{st ? st.text : took}</span>
        <span className="sr" id={`${titleId}-q`}>{q.question} {questionStatus(q)}.</span>
      </button>
    );
  }
  const yes = q.state === "answered" && q.outcome?.decision !== "denied";
  const no = q.state === "expired" || q.state === "cancelled" || q.outcome?.decision === "denied";
  return (
    <div className="settled">
      <Icon name={yes ? "check" : no ? "x" : "ask"} className={yes ? "ok" : undefined} />
      <b id={titleId}>{q.question}{q.recorded?.map((answer, i) => <small key={i}>{answer}</small>)}</b>
      <span>{questionStatus(q)}</span>
    </div>
  );
}
