import { useEffect, useRef, type ReactNode } from "react";
import { tailOf } from "./anchor";
import { Line } from "./Line";
import type { ConversationHead, LineItem, Question } from "./props";
import { positionKey, useReadingPosition } from "./useReadingPosition";

export interface TalkProps {
  /** The host and epoch shown; a position is remembered within it only. */
  readonly scope?: string;
  readonly head: ConversationHead;
  readonly items: readonly LineItem[];
  readonly questions: ReadonlyMap<string, Question>;
  /** The step the work pane shows. */
  readonly shown: string | null;
  /** The steps whose changed files the work pane lists now. */
  readonly covered: ReadonlySet<string>;
  readonly paned: boolean;
  /** The question standing at the foot of the work pane, left out of the line. */
  readonly onPlate: string | null;
  readonly now: number;
  readonly onPick: (workId: string) => void;
  readonly onOlder: () => void;
  readonly onRetry?: (messageId: string) => void;
  /** Finds the message that took the place of one that left the line. */
  readonly refind?: (id: string) => string | null;
  /** The question, when there is no work pane to hold it. */
  readonly plate?: ReactNode;
  readonly composer: ReactNode;
}

// The conversation: its history, the line, and the composer at its foot.
export function Talk(p: TalkProps) {
  const scroller = useRef<HTMLDivElement>(null);
  const content = useRef<HTMLDivElement>(null);
  const tail = tailOf(p.items);
  const { unseen, jumpToEnd } = useReadingPosition(scroller, content, positionKey(p.scope ?? "", p.head.id), tail, p.items, p.refind);

  // Ask for an older page when the reader nears the top; the anchor keeps them in place.
  const top = useRef<HTMLDivElement>(null);
  const { hasOlder, loadingOlder } = p.head;
  const onOlder = useRef(p.onOlder);
  onOlder.current = p.onOlder;
  useEffect(() => {
    const el = top.current;
    if (!el || !hasOlder || loadingOlder || typeof IntersectionObserver === "undefined") return;
    const io = new IntersectionObserver((e) => e.some((x) => x.isIntersecting) && onOlder.current(), { root: scroller.current, rootMargin: "400px 0px 0px 0px" });
    io.observe(el);
    return () => io.disconnect();
  }, [hasOlder, loadingOlder, p.head.id]);

  return (
    <section className="talk" aria-label="Conversation">
      <div className="talk-in" ref={scroller} tabIndex={0} aria-label={`Conversation: ${p.head.title}`}>
        <div ref={content}>
          <div ref={top} aria-live="polite">
            <HistoryState head={p.head} onOlder={p.onOlder} />
          </div>
          <Line
            items={p.items}
            questions={p.questions}
            agent={p.head.agent}
            shown={p.shown}
            covered={p.covered}
            paned={p.paned}
            onPlate={p.onPlate}
            now={p.now}
            onPick={p.onPick}
            {...(p.onRetry ? { onRetry: p.onRetry } : {})}
          />
        </div>
      </div>
      {p.plate}
      <div className="foot">
        {unseen && <button className="newer" onClick={jumpToEnd}>New messages</button>}
        {p.composer}
      </div>
    </section>
  );
}

function HistoryState({ head, onOlder }: { head: ConversationHead; onOlder: () => void }) {
  if (head.loadingOlder || head.history === "loading") return <p className="hist">Reading earlier messages…</p>;
  if (head.history === "unavailable") {
    return <p className="hist">Earlier messages are not available{head.historyReason ? `: ${head.historyReason}` : "."}</p>;
  }
  if (head.hasOlder) return <button className="hist" onClick={onOlder}>Show earlier messages</button>;
  // The helper has read all it can; the agent's own record holds the rest.
  if (head.history === "partial") return <p className="hist">Earlier messages are in the terminal.</p>;
  return null;
}
