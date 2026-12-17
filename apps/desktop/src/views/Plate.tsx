import { forwardRef, useEffect, useLayoutEffect, useRef, type Ref } from "react";
import { Command } from "./Command";
import { Icon } from "./Icons";
import type { Question, Work } from "./props";
import { Spring } from "./spring";
import { isLive } from "./steps";
import { stepState } from "./StepRows";
import { lasting, questionStatus, questionWords } from "./words";

// The question, attached at the foot of the work pane: what is asked, the
// exact command or the choices, and where it runs. This window does not
// answer yet, so in place of buttons it says where to answer. Once the
// record says it was answered, and the command it allowed has run, it folds
// into one row that leads to that run.

export interface PlateProps {
  readonly q: Question;
  /** The step that ran this question's command, found by its exact text after the question. */
  readonly run: Work | null;
  /** True when the question arrived while the conversation was open; it then slides in. */
  readonly arrive: boolean;
  readonly now: number;
  readonly onShowStep: (workId: string) => void;
}

const RESPONSE = 0.5;

/** Folded: nothing is pending any more, and nothing it started is still running. */
export const isFolded = (q: Question, run: Work | null): boolean => !questionWords(q.state).pending && !(run && isLive(run));

export const Plate = forwardRef(function Plate({ q, run, arrive, now, onShowStep }: PlateProps, ref: Ref<HTMLElement>) {
  const el = useRef<HTMLElement | null>(null);
  const folded = isFolded(q, run);
  const titleId = `ask-${q.id}`;

  // Arrival: up out of the pane's foot, on a spring that a second question can turn around.
  const slide = useRef<Spring | null>(null);
  useLayoutEffect(() => {
    const node = el.current;
    if (!node || !arrive) return;
    const s = new Spring(node.offsetHeight + 24, (y) => { node.style.transform = y > 0.5 ? `translateY(${y}px)` : ""; }, RESPONSE);
    slide.current = s;
    s.set(node.offsetHeight + 24);
    s.to(0);
    return () => { s.stop(); node.style.transform = ""; };
  }, [arrive, q.id]);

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
  const where = q.projectName ?? q.action.target;
  return (
    <section ref={setRef} className="plate" tabIndex={0} role="group" aria-labelledby={titleId} aria-describedby={`${titleId}-at`} data-request={q.id}>
      <div className="plate-in">
        <h2 id={titleId}>{q.question}</h2>
        {q.state !== "open" && (
          <p className="slot">{allowed ? "Allowed" : questionStatus(q)}{words.how && q.state === "uncertain" ? `. ${words.how}` : ""}</p>
        )}
        {q.action.command ? (
          <Command text={q.action.command} label="Command" />
        ) : (
          q.choices.length > 1 && (
            <ol className="choices" aria-label="Choices">
              {q.choices.map((c) => <li key={c.id}>{c.label}</li>)}
            </ol>
          )
        )}
        {run && isLive(run) ? (
          <p className="running">
            <i className="spin" aria-hidden="true" />
            <b>Running</b>
            <span>{lasting(run.startedAt, null, now)}</span>
          </p>
        ) : (
          <div className="keys" id={`${titleId}-at`}>
            {where && <span className="where"><Icon name="folder" /><span>{where}</span></span>}
            {q.state === "open" && (
              <span className="answer-at"><Icon name="term" />Answer in the terminal on {q.machine}</span>
            )}
          </div>
        )}
      </div>
    </section>
  );
});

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
      <b id={titleId}>{q.question}</b>
      <span>{questionStatus(q)}</span>
    </div>
  );
}
