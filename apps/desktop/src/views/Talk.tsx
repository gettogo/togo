import { startTransition, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode, type RefObject } from "react";
import { tailOf } from "./anchor";
import { groupSteps } from "./steps";
import { Line } from "./Line";
import { letGo, picture, play, type Picture } from "./motion";
import type { ConversationHead, LineItem, Question } from "./props";
import { positionKey, rememberedAnchor, useReadingPosition } from "./useReadingPosition";

/** Stops drawn at first, and how many more each time the reader nears the top. */
const DRAWN = 300;
const MORE = 120;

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
  readonly onPlate: ReadonlySet<string>;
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
  const key = positionKey(p.scope ?? "", p.head.id);

  // A long conversation draws its newest stops first. The first one drawn is
  // kept by ID, so messages arriving at either end never move it; null draws all.
  const ids = useMemo(() => groupSteps(p.items).map((u) => (u.kind === "steps" ? u.id : u.item.id)), [p.items]);
  const [first, setFirst] = useState<{ key: string; id: string | null } | null>(null);
  let firstId: string | null;
  if (first?.key === key) firstId = first.id;
  else {
    // A place read before is drawn again, with some room above it.
    const back = rememberedAnchor(key);
    const at = back ? ids.indexOf(back) : -1;
    const start = at >= 0 ? Math.max(0, Math.min(at - 50, ids.length - DRAWN)) : ids.length - DRAWN;
    firstId = start > 0 ? ids[start]! : null;
  }
  useEffect(() => { if (first?.key !== key) setFirst({ key, id: firstId }); });
  const found = firstId === null ? 0 : ids.indexOf(firstId);
  const from = found < 0 ? Math.max(0, ids.length - DRAWN) : found;

  const tail = tailOf(p.items);
  // Drawing earlier stops changes the line as much as new messages do.
  const drawn = useMemo(() => ({ items: p.items, from }), [p.items, from]);
  const { unseen, jumpToEnd } = useReadingPosition(scroller, content, key, tail, drawn, p.refind);
  const slot = useRef<HTMLDivElement>(null);
  useRise(slot, unseen);

  // Near the top: first draw the stops waiting above, then ask for an older
  // page. Either way the anchor keeps the reader in place.
  const top = useRef<HTMLDivElement>(null);
  const { hasOlder, loadingOlder } = p.head;
  const near = useRef(() => {});
  near.current = () => {
    // Drawn as a transition, so the work can spread over frames while the reader scrolls.
    if (from > 0) startTransition(() => setFirst({ key, id: from - MORE > 0 ? ids[from - MORE]! : null }));
    else if (hasOlder && !loadingOlder) p.onOlder();
  };
  useEffect(() => {
    const el = top.current;
    if (!el || (from === 0 && (!hasOlder || loadingOlder)) || typeof IntersectionObserver === "undefined") return;
    const io = new IntersectionObserver((e) => e.some((x) => x.isIntersecting) && near.current(), { root: scroller.current, rootMargin: "600px 0px 0px 0px" });
    io.observe(el);
    return () => io.disconnect();
  }, [hasOlder, loadingOlder, p.head.id, from]);

  return (
    <section className="talk" aria-label="Conversation">
      <div className="talk-in" ref={scroller} tabIndex={0} aria-label={`Conversation: ${p.head.title}`}>
        <div ref={content}>
          <div ref={top} aria-live="polite">
            {from > 0 ? <button tabIndex={0} className="hist" onClick={() => near.current()}>Show earlier messages</button> : <HistoryState head={p.head} onOlder={p.onOlder} />}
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
            from={from}
            {...(p.onRetry ? { onRetry: p.onRetry } : {})}
          />
        </div>
      </div>
      {rememberedAnchor(key) && <span key={key} aria-hidden="true" className="resume" />}
      {p.plate}
      <div className="foot">
        <div className="newer-slot" ref={slot}>
          {unseen && <button tabIndex={0} className="newer" onClick={jumpToEnd}>New messages</button>}
        </div>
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
  if (head.hasOlder) return <button tabIndex={0} className="hist" onClick={onOlder}>Show earlier messages</button>;
  // The helper has read all it can; the agent's own record holds the rest.
  if (head.history === "partial") return <p className="hist">Earlier messages are in the terminal.</p>;
  return null;
}

/**
 * The new-messages pill belongs to the conversation's foot, where the new
 * messages are: it rises out of the foot when they come in below and sinks
 * back into it once they are read.
 */
function useRise(slot: RefObject<HTMLElement | null>, up: boolean) {
  const last = useRef(up);
  const going = useRef<Picture | null>(null);
  if (last.current && !up && slot.current) going.current = picture(slot.current.querySelector(".newer"), slot.current, { dur: "--m-move" });
  useLayoutEffect(() => {
    const was = last.current;
    last.current = up;
    const el = slot.current;
    const pic = going.current;
    going.current = null;
    if (!el || was === up) return;
    const depth = el.offsetHeight;
    if (up) play(el.querySelector<HTMLElement>(".newer"), { y: depth }, { dur: "--m-move" });
    else letGo(pic, el, { y: depth, opacity: 1 }, { dur: "--m-move", ease: "--ease-move" });
  }, [slot, up]);
}
