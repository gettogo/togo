import { useId } from "react";
import { fill, wordsIssue, type Field, type Filled } from "../data/form";
import type { Answer } from "../seam/types";
import { useReplyDraft } from "./ReplyMemory";
import type { Question } from "./props";
import "../styles/reply.css";

// A form has no scalar choices, so its submit button cannot mask a choice.
const SUBMIT = "form";
export function useReplyFields(q: Question) {
  const { values, set } = useReplyDraft(q);
  const agent = q.agentId ?? "";
  const form = q.fields && fill(q.fields, values, agent);
  const options = q.choices.filter((c) => !c.acceptsText);
  const text = (id: string) => values.get(id)?.text ?? "";
  const issue = (id: string) => wordsIssue(agent, options, text(id));
  const answer = (id: string): Answer | null => {
    if (q.fields) return id === SUBMIT && form?.answers ? { answers: form.answers } : null;
    if (!q.answerable?.includes(id)) return null;
    const c = q.choices.find((x) => x.id === id);
    if (!c) return null;
    if (!c.acceptsText) return { choiceId: id };
    return issue(id) ? null : { choiceId: id, text: text(id) };
  };
  return { form, text, issue, set, answer };
}

export type Editor = ReturnType<typeof useReplyFields>;

export function TypedReply({ id, label, editor }: { id: string; label: string; editor: Editor }) {
  const value = editor.text(id);
  const issue = value && editor.issue(id);
  return (
    <div className="typed-reply">
      <label>{label}
        <textarea rows={2} value={value} onChange={(e) => editor.set(id, { picks: [], text: e.currentTarget.value })} />
      </label>
      {issue && <small role="status">{issue}</small>}
      <Send id={id} ready={!editor.issue(id)} />
    </div>
  );
}

function Send({ id, ready }: { id: string; ready: boolean }) {
  return <button type="button" className="btn send-answer" style={{ transform: "none" }} disabled={!ready} data-choice={ready ? id : undefined}>Send answer</button>;
}

export function ReplyFields({ editor, enabled }: { editor: Editor; enabled: boolean }) {
  const { form, set } = editor;
  if (!form) return null;
  return (
    <div className="reply-fields">
      <div className="field-list">
        {form.shown.map((f) => <OneField key={f.field.id} {...f} enabled={enabled} change={(v) => set(f.field.id, v)} />)}
      </div>
      {enabled && <Send id={SUBMIT} ready={form.answers !== null} />}
    </div>
  );
}

function OneField({ field: q, value, issue, enabled, change }: Filled & { enabled: boolean; change: (v: Field) => void }) {
  const name = useId();
  const { picks, text } = value;
  const select = (id: string, checked: boolean) => {
    if (!q.multi) change({ picks: [id], text: "" });
    else change({ picks: checked ? [...picks, id] : picks.filter((p) => p !== id), text });
  };
  return (
    <fieldset disabled={!enabled}>
      <legend>{q.header && <small>{q.header}</small>}{q.prompt}</legend>
      {(q.multi || q.required === false) && <small>{[q.multi && "Select any that apply", q.required === false && "Optional"].filter(Boolean).join(" · ")}</small>}
      {q.options.map((o) => (
        <label key={o.id}>
          <input type={q.multi ? "checkbox" : "radio"} name={name} checked={picks.includes(o.id)} onChange={(e) => select(o.id, e.currentTarget.checked)} />
          <span>{o.label}{o.detail && <small>{o.detail}</small>}</span>
        </label>
      ))}
      {q.allowText && <label className="written">{q.options.length ? "Other" : "Your answer"}
        <textarea rows={2} value={text} onChange={(e) => change({ picks: q.multi ? picks : [], text: e.currentTarget.value })} />
      </label>}
      {enabled && !q.multi && q.required === false && picks.length > 0 &&
        <button type="button" className="clear-option" onClick={() => change({ picks: [], text: "" })}>Clear selection</button>}
      {issue && <small role="status">{issue}</small>}
    </fieldset>
  );
}
