import { useLayoutEffect, useRef, type KeyboardEvent } from "react";
import { Icon } from "./Icon";
import type { Draft, DraftConflict, Question } from "./props";
import { questionStatus, questionWords } from "./words";

export interface DockProps {
  readonly agent: string;
  readonly draft: Draft;
  readonly conflict: DraftConflict | null;
  /** The question asked now in this conversation, if any; the dock leads back to it. */
  readonly question: Question | null;
  readonly onChange: (text: string) => void;
  readonly onResolve: (keep: "mine" | "theirs") => void;
  readonly onShowQuestion: (id: string) => void;
}

const statusWords: Record<Draft["status"], string> = {
  saved: "Saved",
  saving: "Saving…",
  unsaved: "Not saved yet",
  failed: "Could not save. Your text is still here.",
};

// Where you write. In this preview a draft is kept on this computer only;
// nothing here sends, queues or stops anything.
export function Dock({ agent, draft, conflict, question, onChange, onResolve, onShowQuestion }: DockProps) {
  const field = useRef<HTMLTextAreaElement>(null);

  // Grow with the text up to a limit, then scroll inside.
  useLayoutEffect(() => {
    const el = field.current;
    if (!el) return;
    el.style.height = "auto";
    el.style.height = `${Math.min(el.scrollHeight, 168)}px`;
  }, [draft.text, conflict]);

  const onKey = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    // Escape leaves the field without losing anything, back to the line.
    if (e.key === "Escape") {
      e.preventDefault();
      field.current?.blur();
      document.querySelector<HTMLElement>(".apage .scroll")?.focus();
    }
  };

  const hintId = `dock-hint-${draft.conversationId}`;
  return (
    <form className={`dock glass${conflict ? " conflict" : ""}`} aria-label="Draft" onSubmit={(e) => e.preventDefault()}>
      {question && (
        <button type="button" className="dq" onClick={() => onShowQuestion(question.id)}>
          {questionWords(question.state).needsYou && <i className="ring" aria-hidden="true" />}
          <span className="dqt">{questionWords(question.state).needsYou ? <mark className="hl">{question.question}</mark> : question.question}</span>
          <span className="dqa">{question.state === "open" ? "Read the question" : questionStatus(question)}</span>
        </button>
      )}
      {conflict && (
        <div className="clash" role="alert">
          <p><b>Another window saved a different draft.</b> Both are kept until you choose.</p>
          <div className="theirs">
            <span className="lbl">Other window</span>
            <p className="ttxt">{conflict.theirs.text || <span className="quiet">Empty</span>}</p>
          </div>
          <div className="acts">
            <button type="button" className="btn" onClick={() => onResolve("mine")}>Keep mine</button>
            <button type="button" className="btn" onClick={() => onResolve("theirs")}>Use the other</button>
          </div>
          <span className="lbl">Mine</span>
        </div>
      )}
      <textarea
        ref={field}
        rows={1}
        value={draft.text}
        onChange={(e) => onChange(e.target.value)}
        onKeyDown={onKey}
        placeholder={question ? `Or note what to tell ${agent} next` : `Note what to tell ${agent} next`}
        aria-label={`Draft for ${agent}`}
        aria-describedby={hintId}
        spellCheck
      />
      <div className="dfoot" id={hintId}>
        <span className="local"><Icon name="local" />Only on this computer</span>
        <span className={`saved ${draft.status}`} aria-live="polite">{draft.text || draft.rev ? statusWords[draft.status] : ""}</span>
        <span className="sp" />
        <span className="later">Sending is not part of this preview</span>
      </div>
    </form>
  );
}
