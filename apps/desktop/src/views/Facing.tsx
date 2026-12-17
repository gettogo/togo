import { forwardRef, useEffect, useRef } from "react";
import { Command } from "./Command";
import { Icon } from "./Icon";
import { QuestionStop } from "./Question";
import type { Question, RunSummary, Selection, Work } from "./props";
import { StepLabel } from "./StepsStop";
import { clock, lasting, questionWords, runText } from "./words";

/** What the facing page has been asked to show, already resolved by the window. */
export type Facing =
  | { readonly kind: "question"; readonly question: Question }
  | { readonly kind: "work"; readonly work: Work }
  | { readonly kind: "run"; readonly run: RunSummary }
  | { readonly kind: "none"; readonly run: RunSummary | null; readonly steps: readonly Work[]; readonly running: boolean };

export interface FacingProps {
  readonly page: Facing;
  /** In a narrow window the facing page covers the conversation and offers a way back. */
  readonly over: boolean;
  readonly onClose: () => void;
  /** Back from one step or question to the run's list of steps. */
  readonly onBack: () => void;
  readonly onSelect: (s: Selection) => void;
}

export const FacingPage = forwardRef<HTMLElement, FacingProps>(function FacingPage({ page, over, onClose, onBack, onSelect }, ref) {
  return (
    <section id="facing" ref={ref} className={`two${over ? " over" : ""}`} aria-labelledby="facing-title" tabIndex={-1}>
      <div className="inner" key={keyOf(page)}>
        <div className="spreadhd">
          {over && (
            <button className="backto" onClick={onClose}>
              <Icon name="back" />
              <span>Back to the conversation</span>
            </button>
          )}
          {!over && page.kind !== "none" && (
            <button className="backto quietly" onClick={onBack}>
              <Icon name="back" />
              <span>All steps</span>
            </button>
          )}
          <h2 id="facing-title">{title(page)}</h2>
          {!over && (
            <button className="shut" onClick={onClose} aria-label="Close the facing page" title="Close the facing page">
              <Icon name="close" />
            </button>
          )}
        </div>
        <Body page={page} onSelect={onSelect} />
      </div>
    </section>
  );
});

function keyOf(p: Facing): string {
  if (p.kind === "question") return `q-${p.question.id}`;
  if (p.kind === "work") return `w-${p.work.id}`;
  if (p.kind === "run") return `r-${p.run.id}`;
  return "none";
}

function title(p: Facing): string {
  if (p.kind === "question") return questionWords(p.question.state).needsYou ? "Waiting for you" : "Question";
  if (p.kind === "work") return p.work.title;
  return "This run";
}

function Body({ page, onSelect }: { page: Facing; onSelect: (s: Selection) => void }) {
  switch (page.kind) {
    case "question":
      return <QuestionStop q={page.question} level={3} />;
    case "work":
      return <WorkDetail w={page.work} />;
    case "run":
      return <RunDetail r={page.run} />;
    case "none":
      return (
        <>
          {page.run ? <RunDetail r={page.run} /> : <p className="quiet hint">No run has been recorded yet.</p>}
          {page.run && <StepList steps={page.steps} running={page.running} onSelect={onSelect} />}
        </>
      );
  }
}

// The run's steps on the line, oldest first. Earlier history can hold more. Each one leads to its stop on the line.
// While the run goes on, a new step comes into view unless the reader scrolled up.
function StepList({ steps, running, onSelect }: { steps: readonly Work[]; running: boolean; onSelect: (s: Selection) => void }) {
  const end = useRef<HTMLLIElement>(null);
  const count = steps.length;
  useEffect(() => {
    const el = end.current;
    const box = el?.closest(".two");
    if (!el || !box || !running) return;
    if (box.scrollHeight - box.scrollTop - box.clientHeight < 120) el.scrollIntoView({ block: "nearest" });
  }, [count, running]);
  if (!count) return <p className="quiet hint">{running ? "Steps show here as the agent takes them." : "No steps from this run are shown here."}</p>;
  return (
    <>
      <h3 className="stepshd">{count === 1 ? "1 step shown" : `${count} steps shown`}</h3>
      <ol className="steplist">
        {steps.map((w, i) => (
          <li key={w.id} ref={i === count - 1 ? end : undefined}>
            <button className={`note${w.state === "running" || w.state === "waiting" ? " live" : ""}`} onClick={() => onSelect({ kind: "work", id: w.id })}>
              <StepLabel w={w} />
            </button>
          </li>
        ))}
      </ol>
    </>
  );
}

function WorkDetail({ w }: { w: Work }) {
  const took = lasting(w.startedAt, w.endedAt);
  const state =
    w.state === "ok" ? "Done" :
    w.state === "running" ? "Running" :
    w.state === "waiting" ? "Waiting" :
    w.state === "failed" ? "Failed" :
    w.state === "denied" ? "Not allowed" :
    w.state === "cancelled" ? "Cancelled" :
    w.state === "interrupted" ? "Interrupted" : "Recorded";
  return (
    <div className="detail">
      <dl className="facts">
        <div><dt>State</dt><dd>{state}{w.exitCode != null ? `, exit ${w.exitCode}` : ""}</dd></div>
        <div><dt>Started</dt><dd>{clock(w.startedAt)}</dd></div>
        {took && <div><dt>{w.endedAt ? "Took" : "Running for"}</dt><dd>{took}</dd></div>}
      </dl>
      <h3>Input</h3>
      {w.input ? <Command text={w.input} /> : <p className="quiet">No input was recorded.</p>}
      <h3>Output</h3>
      {w.output ? (
        <pre className="out mono" tabIndex={0} aria-label="Output, last part">{w.output}</pre>
      ) : (
        <p className="quiet">{w.endedAt ? "No output was recorded." : "Output appears when the step ends."}</p>
      )}
      {w.files.length > 0 && (
        <>
          <h3>Files</h3>
          <ul className="flist">
            {w.files.map((f) => (
              <li key={f.path}>
                <span className="mono tok">{f.path}</span>
                <span className="cnt"><b className="add">+{f.add}</b>{f.del > 0 && <> <b className="del">−{f.del}</b></>}</span>
              </li>
            ))}
          </ul>
          <p className="quiet hint">The full patch comes when the helper can say which run made it.</p>
        </>
      )}
    </div>
  );
}

function RunDetail({ r }: { r: RunSummary }) {
  return (
    <div className="detail">
      <p className="runline">{runText(r)}</p>
      <dl className="facts">
        <div><dt>Started</dt><dd>{clock(r.startedAt)}</dd></div>
        {r.endedAt && <div><dt>Ended</dt><dd>{clock(r.endedAt)}</dd></div>}
        {r.reason && <div><dt>Reason</dt><dd>{r.reason}</dd></div>}
      </dl>
    </div>
  );
}
