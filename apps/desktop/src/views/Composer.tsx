import { useLayoutEffect, useRef, useState, type KeyboardEvent } from "react";
import type { Draft, DraftConflict } from "./props";

export interface ComposerProps {
  readonly agent: string;
  readonly draft: Draft;
  readonly conflict: DraftConflict | null;
  /** True while a question can be reached with Command-J. */
  readonly asking: boolean;
  readonly onChange: (text: string) => void;
  readonly onResolve: (keep: "mine" | "theirs") => void;
  /** Drops a third text and shows the saved versions. */
  readonly onShowSaved: () => void;
}

const statusWords: Record<Draft["status"], string> = {
  saved: "Saved",
  saving: "Saving…",
  unsaved: "Not saved yet",
  failed: "Could not save. Your text is still here.",
};

// Where you write. A draft is kept on this computer only; nothing here
// sends, queues or stops anything, so there is no send button.
export function Composer({ agent, draft, conflict, asking, onChange, onResolve, onShowSaved }: ComposerProps) {
  const field = useRef<HTMLTextAreaElement>(null);

  // Grow with the text up to a limit, then scroll inside.
  useLayoutEffect(() => {
    const el = field.current;
    if (!el) return;
    el.style.height = "auto";
    el.style.height = `${Math.min(el.scrollHeight, 168)}px`;
  }, [draft.text, conflict]);

  const onKey = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    // Escape leaves the field without losing anything, back to the conversation.
    if (e.key === "Escape") {
      e.preventDefault();
      field.current?.blur();
      document.querySelector<HTMLElement>(".talk-in")?.focus();
    }
  };

  const hintId = `draft-hint-${draft.conversationId}`;
  const status = draft.text || draft.rev ? statusWords[draft.status] : "";
  return (
    <form className="compose" aria-label="Draft" onSubmit={(e) => e.preventDefault()} onClick={(e) => { if ((e.target as HTMLElement).closest("button, .clash, textarea") === null) field.current?.focus(); }}>
      {draft.third && <Third key={draft.conversationId} text={draft.text} onShowSaved={onShowSaved} />}
      {conflict && (
        <div className="clash" role="alert">
          <p>
            <b>Another window saved a different draft.</b>{" "}
            {conflict.kept ? "Both are kept until you choose." : "Yours is not kept yet."}
          </p>
          <span className="lbl">Other window</span>
          <p className="ttxt">{conflict.theirs.text || <span className="quiet">Empty</span>}</p>
          <div className="acts">
            <button tabIndex={0} type="button" className="btn" onClick={() => onResolve("mine")}>Keep mine</button>
            <button tabIndex={0} type="button" className="btn" onClick={() => onResolve("theirs")}>Use the other</button>
          </div>
          <span className="lbl">Mine</span>
        </div>
      )}
      <div className="field">
        <textarea
          ref={field}
          rows={1}
          value={draft.text}
          onChange={(e) => onChange(e.target.value)}
          onKeyDown={onKey}
          placeholder={`Note for ${agent}`}
          aria-label={`Draft for ${agent}`}
          aria-describedby={hintId}
          spellCheck
        />
        {status && <span className={`st ${draft.status}`} aria-live="polite">{status}</span>}
        {asking && !draft.text && <kbd aria-hidden="true">⌘J question</kbd>}
        <span className="sr" id={hintId}>
          Kept only on this computer; this window does not send it.{asking ? " Command J goes to the question." : ""}
        </span>
      </div>
    </form>
  );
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
        <button tabIndex={0} type="button" className="btn" onClick={copy}>{copied ? "Copied" : "Copy this one"}</button>
        <button tabIndex={0} type="button" className="btn" onClick={show}>
          {confirm && !copied ? "Press again to drop this one" : "Show the saved versions"}
        </button>
      </div>
    </div>
  );
}
