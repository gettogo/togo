import { useEffect, useRef, useState, type ReactNode } from "react";
import { tailOf } from "./anchor";
import { Line } from "./Line";
import type { ConversationHead, LineItem, Question, Selection } from "./props";
import { positionKey, useReadingPosition } from "./useReadingPosition";

export interface ConversationProps {
  /** The host and epoch shown; a position is remembered within it only. */
  readonly scope?: string;
  readonly head: ConversationHead;
  readonly items: readonly LineItem[];
  readonly questions: ReadonlyMap<string, Question>;
  readonly selection: Selection | null;
  readonly facing: boolean;
  readonly running: boolean;
  readonly onSelect: (s: Selection) => void;
  readonly onOlder: () => void;
  readonly onRetry?: (messageId: string) => void;
  /** Header tools, such as the Split and Focus switch. */
  readonly tools: ReactNode;
  readonly banner: ReactNode;
  readonly dock: ReactNode;
  /** Finds the message that took the place of one that left the line. */
  readonly refind?: (id: string) => string | null;
}

export function Conversation(p: ConversationProps) {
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

  // The bar names the job only once its headline has scrolled out of sight.
  const [titleShown, setTitleShown] = useState(false);
  useEffect(() => {
    const root = scroller.current;
    const h = content.current?.querySelector<HTMLElement>("h1.you");
    if (!root || !h || typeof IntersectionObserver === "undefined") { setTitleShown(false); return; }
    const io = new IntersectionObserver(([e]) => setTitleShown(!!e && !e.isIntersecting), { root, rootMargin: "-52px 0px 0px 0px" });
    io.observe(h);
    return () => io.disconnect();
  }, [p.head.id, p.items.length]);

  // The page leaves room under the text for the dock as it grows, so the last line is never under it.
  const page = useRef<HTMLElement>(null);
  const dockAt = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const d = dockAt.current;
    const pg = page.current;
    if (!d || !pg || typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(() => pg.style.setProperty("--dock-h", `${d.offsetHeight}px`));
    ro.observe(d);
    return () => ro.disconnect();
  }, []);

  const by = [p.head.agent, p.head.projectName && `in ${p.head.projectName}`].filter(Boolean).join(" ");
  const firstIsPrompt = p.items[0]?.kind === "prompt";

  return (
    <main className="apage" aria-labelledby="page-title" ref={page}>
      <header className="ahd" data-tauri-drag-region>
        <b id="page-title" className={`ttl${titleShown ? " shown" : ""}`}>{p.head.title}</b>
        <span className="sp" />
        {p.tools}
      </header>
      {p.banner}
      <div className="scroll" ref={scroller} tabIndex={0} aria-label={`Conversation: ${p.head.title}`}>
        <div className="sheet" ref={content}>
          <div ref={top} className="history" aria-live="polite">
            <HistoryState head={p.head} onOlder={p.onOlder} />
          </div>
          {!firstIsPrompt && (
            <>
              <h1 className="you cut">{p.head.title}</h1>
              <p className="by">{by}</p>
            </>
          )}
          <Line
            items={p.items}
            questions={p.questions}
            agent={p.head.agent}
            by={by}
            selection={p.selection}
            facing={p.facing}
            running={p.running}
            onSelect={p.onSelect}
            {...(p.onRetry ? { onRetry: p.onRetry } : {})}
          />
        </div>
      </div>
      <div className="dockat" ref={dockAt}>
        {unseen && (
          <button className="newer" onClick={jumpToEnd}>
            New messages
          </button>
        )}
        {p.dock}
      </div>
    </main>
  );
}

function HistoryState({ head, onOlder }: { head: ConversationHead; onOlder: () => void }) {
  if (head.loadingOlder || head.history === "loading") return <p className="hist">Reading earlier messages…</p>;
  if (head.history === "unavailable") {
    return <p className="hist cut">Earlier messages are not available{head.historyReason ? `: ${head.historyReason}` : "."}</p>;
  }
  if (head.hasOlder) {
    return <button className="hist older" onClick={onOlder}>Show earlier messages</button>;
  }
  // The helper has read all it can; the agent's own record holds the rest.
  if (head.history === "partial") return <p className="hist cut">Earlier messages are in the terminal.</p>;
  return null;
}
