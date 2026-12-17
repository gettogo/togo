import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Conversation } from "./Conversation";
import { Dock } from "./Dock";
import { FacingPage, type Facing } from "./Facing";
import { Icon } from "./Icon";
import { Index } from "./Index";
import type { ConversationHead, Draft, DraftConflict, JobRow, Layout, LineItem, Machine, ProjectGroup, Question, RunSummary, Selection } from "./props";
import { Banner, Blank } from "./Status";
import { currentSteps } from "./steps";
import { keepReadingPositions } from "./useReadingPosition";
import { useAnnouncer, useMedia, useTextSize, useWindowKeys } from "./windowHooks";
import { questionWords } from "./words";

export interface OpenConversation {
  readonly head: ConversationHead;
  readonly items: readonly LineItem[];
  readonly questions: ReadonlyMap<string, Question>;
  readonly running: boolean;
  readonly lastRun: RunSummary | null;
}

export interface WindowProps {
  /** The host and epoch shown; reading positions are kept per scope. */
  readonly scope?: string;
  readonly groups: readonly ProjectGroup[];
  readonly machine: Machine;
  readonly openId: string | null;
  readonly conversation: OpenConversation | null;
  readonly draft: Draft | null;
  readonly conflict: DraftConflict | null;
  readonly onOpen: (id: string) => void;
  readonly onOlder: (conversationId: string) => void;
  /** Asks again for a message whose text could not be read. */
  readonly onRetry?: (messageId: string) => void;
  readonly onDraft: (conversationId: string, text: string) => void;
  readonly onResolve: (conversationId: string, keep: "mine" | "theirs") => void;
  /** Drops a third text and shows the saved versions. */
  readonly onShowSaved?: (conversationId: string) => void;
  /** Finds the message that took the place of one that left the line. */
  readonly refind?: (id: string) => string | null;
  /** Start in Focus instead of Split; the window remembers the switch after that. */
  readonly initialLayout?: Layout;
}

// The question asked now: one that needs the reader first, else one still pending.
const openQuestion = (c: OpenConversation): Question | null => {
  const qs = [...c.questions.values()];
  return qs.find((q) => questionWords(q.state).needsYou) ?? qs.find((q) => questionWords(q.state).pending) ?? null;
};

export function Window(p: WindowProps) {
  const [layout, setLayout] = useState<Layout>(p.initialLayout ?? "split");
  const [find, setFind] = useState("");
  // What each conversation's facing page shows, chosen by the reader; null is the run's steps.
  const [picked, setPicked] = useState<ReadonlyMap<string, Selection | null>>(new Map());
  const [facingOpen, setFacingOpen] = useRemembered(FACING_KEY);
  const [over, setOver] = useState(false);
  // Below this width the conversation keeps the room and details lie over it on demand.
  const narrow = useMedia("(max-width: 1199px)");
  const { announce, region } = useAnnouncer();
  useTextSize();

  const facingRef = useRef<HTMLElement>(null);
  const returnTo = useRef<HTMLElement | null>(null);
  const c = p.conversation;
  const id = c?.head.id ?? null;
  const canFace = layout === "split" && !!c;
  const beside = canFace && !narrow && facingOpen;
  const shown = beside || (canFace && narrow && over);
  const q = c ? openQuestion(c) : null;

  // A reader's own choice wins; otherwise an open question is what an open facing page shows.
  const selection: Selection | null = id && picked.has(id) ? (picked.get(id) ?? null) : q ? { kind: "question", id: q.id } : null;
  const page = useMemo<Facing>(() => resolve(c, selection), [c, selection]);

  // Choosing a stop opens the facing page; nothing else ever does.
  const select = useCallback(
    (s: Selection) => {
      if (!id) return;
      returnTo.current = document.activeElement as HTMLElement | null;
      setPicked((m) => new Map(m).set(id, s));
      if (narrow) setOver(true);
      else setFacingOpen(true);
    },
    [id, narrow, setFacingOpen],
  );

  // From the facing page's list: also bring that stop into view on the line.
  const selectFromList = useCallback(
    (s: Selection) => {
      select(s);
      const at = document.querySelector<HTMLElement>(`.line [data-works~="${CSS.escape(s.id)}"], .line [data-anchor="${CSS.escape(s.id)}"]`);
      at?.scrollIntoView({ block: "center" });
    },
    [select],
  );

  const back = useCallback(() => { if (id) setPicked((m) => new Map(m).set(id, null)); }, [id]);

  const closeFacing = useCallback(() => {
    if (narrow) {
      setOver(false);
      // Back to the same stop on the line, which never moved underneath.
      requestAnimationFrame(() => returnTo.current?.focus());
      return;
    }
    setFacingOpen(false);
  }, [narrow, setFacingOpen]);

  // Positions from another host or epoch would land on the wrong messages.
  useEffect(() => { if (p.scope !== undefined) keepReadingPositions(p.scope); }, [p.scope]);
  useEffect(() => setOver(false), [id, narrow]);
  useEffect(() => {
    if (over) facingRef.current?.focus();
  }, [over]);

  // Announce new questions without moving focus or selection.
  const needs = useMemo(() => p.groups.flatMap((g) => g.rows.filter((r): r is JobRow => !r.unreadable && r.attention === "needs")), [p.groups]);
  const known = useRef<Set<string> | null>(null);
  useEffect(() => {
    const now = new Set(needs.map((r) => r.id));
    // The first copy sets the baseline; only questions after it are news.
    if (!p.groups.length) return;
    if (known.current) for (const r of needs) if (!known.current.has(r.id)) announce(`${r.title} needs you.`);
    known.current = now;
  }, [needs, announce, p.groups.length]);

  useWindowKeys({
    toggleLayout: () => setLayout((l) => (l === "split" ? "focus" : "split")),
    layout: setLayout,
    find: () => {
      setLayout("split");
      requestAnimationFrame(() => document.querySelector<HTMLInputElement>(".idx .find")?.focus());
    },
    escape: () => (over ? (closeFacing(), true) : false),
  });

  const jobs = p.groups.reduce((n, g) => n + g.rows.length, 0);
  const tools = (
    <>
      {canFace && (
        <button
          className="tool"
          aria-pressed={narrow ? over : facingOpen}
          aria-controls="facing"
          onClick={() => {
            if (!narrow) return setFacingOpen(!facingOpen);
            returnTo.current = document.activeElement as HTMLElement | null;
            setOver(!over);
          }}
        >
          Details
        </button>
      )}
      <div className="seg" role="group" aria-label="Layout">
        <button aria-pressed={layout === "split"} onClick={() => setLayout("split")} title="Split (⌘\\)">
          <Icon name="split" /><span>Split</span>
        </button>
        <button aria-pressed={layout === "focus"} onClick={() => setLayout("focus")} title="Focus (⌘\\)">
          <Icon name="focus" /><span>Focus</span>
        </button>
      </div>
    </>
  );

  return (
    <div className={`win ${layout}${narrow ? " narrow" : ""}${beside ? " spread" : ""}`}>
      {layout === "split" && (
        <Index groups={p.groups} machine={p.machine} openId={p.openId} find={find} onFind={setFind} onOpen={p.onOpen} />
      )}
      {c && p.draft ? (
        <Conversation
          {...(p.scope !== undefined ? { scope: p.scope } : {})}
          head={c.head}
          items={c.items}
          questions={c.questions}
          selection={shown ? selection : null}
          facing={canFace}
          running={c.running}
          onSelect={select}
          onOlder={() => p.onOlder(c.head.id)}
          {...(p.onRetry ? { onRetry: p.onRetry } : {})}
          {...(p.refind ? { refind: p.refind } : {})}
          tools={tools}
          banner={<Banner machine={p.machine} />}
          dock={
            <Dock
              agent={c.head.agent}
              draft={p.draft}
              conflict={p.conflict}
              question={q && !(beside && page.kind === "question" && page.question.id === q.id) ? q : null}
              onChange={(t) => p.onDraft(c.head.id, t)}
              onResolve={(k) => p.onResolve(c.head.id, k)}
              onShowSaved={() => p.onShowSaved?.(c.head.id)}
              onShowQuestion={(qid) => {
                if (canFace) select({ kind: "question", id: qid });
                document.querySelector<HTMLElement>(`.line [data-request="${CSS.escape(qid)}"]`)?.scrollIntoView({ block: "center" });
              }}
            />
          }
        />
      ) : (
        <main className="apage" aria-label="Start">
          <header className="ahd" data-tauri-drag-region>{tools}</header>
          <Banner machine={p.machine} />
          <Blank machine={p.machine} jobs={jobs} waiting={needs.length} />
        </main>
      )}
      {shown && <FacingPage ref={facingRef} page={page} over={narrow} onClose={closeFacing} onBack={back} onSelect={selectFromList} />}
      {region}
    </div>
  );
}

const FACING_KEY = "togo.facingPage";

/** An open or closed state this window keeps between launches. */
function useRemembered(key: string): [boolean, (v: boolean) => void] {
  const [on, setOn] = useState(() => {
    try { return localStorage.getItem(key) !== "closed"; } catch { return true; }
  });
  const set = useCallback((v: boolean) => {
    setOn(v);
    try { localStorage.setItem(key, v ? "open" : "closed"); } catch { /* private mode: keep it for this session */ }
  }, [key]);
  return [on, set];
}

function resolve(c: OpenConversation | null, s: Selection | null): Facing {
  const none: Facing = { kind: "none", run: c?.lastRun ?? null, steps: c ? currentSteps(c.items, c.lastRun?.id ?? null) : [], running: c?.running ?? false };
  if (!c || !s) return none;
  if (s.kind === "question") {
    const q = c.questions.get(s.id);
    return q ? { kind: "question", question: q } : none;
  }
  if (s.kind === "work") {
    const w = c.items.find((i) => i.kind === "work" && i.work.id === s.id);
    return w && w.kind === "work" ? { kind: "work", work: w.work } : none;
  }
  const r = c.items.find((i) => i.kind === "result" && i.run.id === s.id);
  return r && r.kind === "result" ? { kind: "run", run: r.run } : none;
}
