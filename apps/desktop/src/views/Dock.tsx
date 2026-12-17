import { useLayoutEffect, useRef, useState, type KeyboardEvent } from "react";
import { Icon } from "./Icon";
import { NeedsMark, NeedsRing } from "./Needs";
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
  /** Drops a third text and shows the saved versions. */
  readonly onShowSaved: () => void;
  readonly onShowQuestion: (id: string) => void;
}

// A third text: neither of two saved versions. It can be copied, or dropped
// to see the saved ones; dropping asks for a second press unless it was copied.
// Both count only for the very text they were given for: it can still be edited.
function Third({ text, onShowSaved }: { text: string; onShowSaved: () => void }) {
  const [copiedText, setCopied] = useState<string | null>(null);
  const [confirmedText, setConfirmed] = useState<string | null>(null);
  const copied = copiedText === text;
  const confirm = confirmedText === text;
  const copy = () => {
    void navigator.clipboard?.writeText(text).then(() => setCopied(text), () => setCopied(null));
  };
  const show = () => {
    if (copied || confirm) onShowSaved();
    else setConfirmed(text);
  };
  return (
    <div className="clash third" role="alert">
      <p>Two other versions of this draft are saved. This one is not.</p>
      <div className="acts">
        <button type="button" className="btn" onClick={copy}>{copied ? "Copied" : "Copy this one"}</button>
        <button type="button" className="btn" onClick={show}>
          {confirm && !copied ? "Press again to drop this one" : "Show the saved versions"}
        </button>
      </div>
    </div>
  );
}

const statusWords: Record<Draft["status"], string> = {
  saved: "Saved",
  saving: "Saving…",
  unsaved: "Not saved yet",
  failed: "Could not save. Your text is still here.",
};

// Where you write. In this preview a draft is kept on this computer only;
// nothing here sends, queues or stops anything.
export function Dock({ agent, draft, conflict, question, onChange, onResolve, onShowSaved, onShowQuestion }: DockProps) {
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
          {questionWords(question.state).needsYou && <NeedsRing />}
          <span className="dqt"><NeedsMark on={questionWords(question.state).needsYou}>{question.question}</NeedsMark></span>
          <span className="dqa">{question.state === "open" ? "Read the question" : questionStatus(question)}</span>
        </button>
      )}
      {draft.third && <Third key={draft.conversationId} text={draft.text} onShowSaved={onShowSaved} />}
      {conflict && (
        <div className="clash" role="alert">
          <p>
            <b>Another window saved a different draft.</b>{" "}
            {conflict.kept ? "Both are kept until you choose." : "Yours is not kept yet."}
          </p>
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
