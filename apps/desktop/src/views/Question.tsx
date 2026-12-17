import { Command } from "./Command";
import { Icon } from "./Icon";
import { NeedsMark } from "./Needs";
import type { Question } from "./props";
import { clock, questionStatus, questionWords } from "./words";

// One stop per request, the same on the line and on the facing page. The
// choices are shown so the reader knows what is being asked, but this
// preview never answers: the answer goes in the terminal.

export function QuestionStop({ q, level = 2 }: { q: Question; level?: 2 | 3 }) {
  const words = questionWords(q.state);
  const open = words.pending;
  const needs = words.needsYou;
  const H = level === 2 ? "h2" : "h3";
  const where = [q.projectName && `in ${q.projectName}`, `on ${q.machine}`].filter(Boolean).join(" ");
  const titleId = `q-${q.id}`;
  return (
    <div className={`stop${needs ? " open" : " shut"}`} data-request={q.id} role="group" aria-labelledby={titleId}>
      <H id={titleId} className="qh">
        <NeedsMark on={needs}>{q.question}</NeedsMark>
      </H>
      <p className="qwho">
        {q.agent} {verb(q.action.kind)} {where}.
      </p>
      <dl className="qfacts">
        <div>
          <dt>{targetLabel(q.action.kind)}</dt>
          <dd className="mono tok">{q.action.target}</dd>
        </div>
        {q.expiresAt && open && (
          <div>
            <dt>Open until</dt>
            <dd>{clock(q.expiresAt)}</dd>
          </div>
        )}
      </dl>
      {q.action.command && (
        <Command text={q.action.command} label="Full command" />
      )}
      {open ? (
        <>
          {q.state === "open" && (
            <div className="acts" aria-describedby={`${titleId}-how`}>
              {q.choices.map((c) => (
                <button key={c.id} className="btn" disabled aria-disabled="true">
                  {c.label}
                </button>
              ))}
            </div>
          )}
          <p className="how" id={`${titleId}-how`}>
            <Icon name="term" />
            <span>
              {q.state === "open" ? null : <b>{questionStatus(q)}. </b>}
              {words.how}
            </span>
          </p>
        </>
      ) : (
        <p className="ended">
          <Icon name={q.state === "answered" && q.outcome ? "check" : "close"} />
          <span>{questionStatus(q)}</span>
        </p>
      )}
    </div>
  );
}

function verb(kind: string): string {
  if (kind === "command") return "wants to run this";
  if (kind === "edit" || kind === "write") return "wants to change a file";
  if (kind === "web") return "wants to open a page";
  return "is asking";
}

function targetLabel(kind: string): string {
  if (kind === "command") return "Runs in";
  if (kind === "web") return "Address";
  return "Target";
}
