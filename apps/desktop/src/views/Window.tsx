import type { Answer } from "../seam/types";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useFileTrace, useImprint } from "./trace";
import { Composer } from "./Composer";
import { AMark, Icon, PMark } from "./Icons";
import { List } from "./List";
import { isFolded, Plate } from "./Plate";
import type { ConversationHead, Draft, DraftConflict, JobRow, Layout, LineItem, Machine, ProjectGroup, Question, RunSummary, Work } from "./props";
import { Banner, Blank } from "./Status";
import { Talk } from "./Talk";
import { keepReadingPositions } from "./useReadingPosition";
import { useActive, useAnnouncer, useNow, useRoomy, useTextSize, useWindowKeys } from "./windowHooks";
import { usePaneMotion, useSideMotion } from "./windowMotion";
import { questionWords } from "./words";
import { coveredBy, defaultPage, pageId, pagesOf, WorkPane, type NeedPatch, type PatchKey, type PatchOf } from "./Work";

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
  /** The changed lines of a file of the open conversation, where the helper has read them. */
  readonly patchOf?: PatchOf | undefined;
  /** Asks for the lines of a file whose row shows them. */
  readonly onNeedPatch?: NeedPatch | undefined;
  readonly patchKey?: PatchKey | undefined;
  /** Sends one answer; the window calls it only for a press its guard let through. */
  readonly onAnswer?: (shown: { stream: string | null; requestId: string; rev: string }, choiceId: string | Answer) => void;
  /** Finds the message that took the place of one that left the line. */
  readonly refind?: (id: string) => string | null;
  /** Start with the list hidden instead of shown. */
  readonly initialLayout?: Layout;
  /** The stream the window reads; a question seen again on a new one counts as new. */
  readonly stream?: string | null;
}

/**
 * The question at the foot of the work pane: one still pending, the one that
 * needs the reader first; else the last one asked since the last prompt, once
 * the record says how it ended. A question no longer current never stands there.
 */
export function plateQuestion(c: OpenConversation): Question | null {
  const pending = pendingQuestions(c)[0];
  if (pending) return pending;
  for (let i = c.items.length - 1; i >= 0; i--) {
    const it = c.items[i]!;
    if (it.kind === "prompt") return null;
    if (it.kind === "question") {
      const q = c.questions.get(it.requestId);
      return q && (q.state === "answered" || q.state === "expired" || q.state === "cancelled") ? q : null;
    }
  }
  return null;
}

/** Every question still pending, in the order asked; those that need the reader first. */
export function pendingQuestions(c: OpenConversation): Question[] {
  const order = c.items.flatMap((it) => (it.kind === "question" ? [it.requestId] : []));
  const rank = (q: Question) => { const i = order.indexOf(q.id); return i < 0 ? order.length : i; };
  return [...c.questions.values()]
    .filter((q) => questionWords(q.state).pending)
    .sort((a, b) => Number(questionWords(b.state).needsYou) - Number(questionWords(a.state).needsYou) || rank(a) - rank(b));
}

/**
 * The step that ran an allowed command. Only on evidence: the record says
 * the question was allowed, and a step of the same run, recorded after the
 * question, carries exactly that command. Anything less shows no run.
 */
export function runOf(c: OpenConversation, q: Question): Work | null {
  if (q.state !== "answered" || q.outcome?.decision !== "allowed" || !q.action.command) return null;
  const at = c.items.findIndex((it) => it.kind === "question" && it.requestId === q.id);
  if (at < 0) return null;
  for (const it of c.items.slice(at + 1)) {
    if (it.kind === "work" && it.runId === q.runId && it.work.inputKind === "command" && it.work.input === q.action.command) return it.work;
  }
  return null;
}

const NONE: ReadonlySet<string> = new Set();

export function Window(p: WindowProps) {
  const [layout, setLayout] = useState<Layout>(p.initialLayout ?? "split");
  const [find, setFind] = useState("");
  const [finding, setFinding] = useState(false);
  // The page each conversation's work pane shows, chosen by the reader; absent is the default.
  const [picked, setPicked] = useState<ReadonlyMap<string, string>>(new Map());
  const [closed, setClosed] = useState<ReadonlySet<string>>(new Set());
  const { announce, region } = useAnnouncer();
  const now = useNow();
  const body = useRef<HTMLDivElement>(null);
  const roomy = useRoomy(body);
  const plateRef = useRef<HTMLElement | null>(null);
  const win = useRef<HTMLDivElement>(null);
  useTextSize();
  useActive();

  const c = p.conversation;
  const id = c?.head.id ?? null;
  const runId = c?.lastRun?.id ?? null;
  const pages = useMemo(() => (c ? pagesOf(c.items, runId) : []), [c, runId]);
  const chosen = id ? picked.get(id) : undefined;
  const q = c ? plateQuestion(c) : null;
  const others = useMemo(() => (c && q ? pendingQuestions(c).filter((o) => o.id !== q.id) : []), [c, q]);
  const onPlate = useMemo(() => new Set([...(q ? [q.id] : []), ...others.map((o) => o.id)]), [q, others]);
  const run = c && q ? runOf(c, q) : null;
  const page = chosen && pages.some((x) => pageId(x) === chosen) ? chosen : c ? defaultPage(c.items, pages, runId, q && run && !isFolded(q, run) ? run.id : null) : null;
  const covered = useMemo(() => coveredBy(pages.find((x) => pageId(x) === page)), [pages, page]);
  // The pane stands only with something to show; with nothing, the conversation
  // takes the width and a question stands at its foot instead.
  const paned = roomy && !!c && !!page && !(id && closed.has(id));
  useSideMotion(win, layout);
  usePaneMotion(body, paned, id);
  useImprint(body, c?.head);
  useFileTrace(body, id, paned ? page : null);

  // A question that comes while its conversation is open slides in; one there already does not.
  const known = useRef(new Map<string, Set<string>>());
  const arrived = useRef(new Set<string>());
  if (c && id) {
    const seen = known.current.get(id);
    if (!seen) known.current.set(id, new Set(c.questions.keys()));
    else for (const k of c.questions.keys()) if (!seen.has(k)) { seen.add(k); arrived.current.add(k); }
  }

  const pick = useCallback((workId: string) => {
    if (!id) return;
    setPicked((m) => new Map(m).set(id, workId));
    setClosed((s) => { const n = new Set(s); n.delete(id); return n; });
  }, [id]);

  // From the pane's list of files: also bring that step into view on the line.
  const pickAndShow = useCallback((workId: string) => {
    pick(workId);
    document.querySelector<HTMLElement>(`.line [data-works~="${CSS.escape(workId)}"]`)?.scrollIntoView({ block: "nearest" });
  }, [pick]);

  // Positions from another host or epoch would land on the wrong messages.
  useEffect(() => { if (p.scope !== undefined) keepReadingPositions(p.scope); }, [p.scope]);

  // Announce new questions without moving focus or selection.
  const needs = useMemo(() => p.groups.flatMap((g) => g.rows.filter((r): r is JobRow => !r.unreadable && r.attention === "needs")), [p.groups]);
  const told = useRef<Set<string> | null>(null);
  const announced = useRef<string | null>(null);
  useEffect(() => {
    // The first nonempty copy sets the baseline. Later copies can remove every job.
    if (!p.groups.length && !told.current) return;
    const waiting = new Set(needs.map((r) => r.id));
    if (announced.current !== null && !waiting.has(announced.current)) {
      announced.current = null;
      announce(null);
    }
    if (told.current) for (const r of needs) if (!told.current.has(r.id)) {
      announced.current = r.id;
      announce(`${r.title} needs you.`);
    }
    told.current = waiting;
  }, [needs, announce, p.groups.length]);

  useWindowKeys({
    toggleLayout: () => setLayout((l) => (l === "split" ? "focus" : "split")),
    layout: setLayout,
    find: () => { setLayout("split"); setFinding(true); requestAnimationFrame(() => document.querySelector<HTMLInputElement>(".find:not(.ghost) input")?.focus()); },
    // Command-J goes to the question on purpose; it never takes the focus by itself.
    // Going there again from the question itself counts as going there on purpose too.
    question: () => {
      const el = document.querySelector<HTMLElement>(".plate");
      if (el && document.activeElement === el) el.blur();
      el?.focus();
      return !!el;
    },
    escape: () => false,
  });

  const plate = c && q ? (
    <Plate ref={plateRef} q={q} run={run} arrive={arrived.current.has(q.id)} inPane={paned} now={now} onShowStep={pick} others={others} stream={p.stream ?? null} {...(p.onAnswer ? { onAnswer: p.onAnswer } : {})} />
  ) : null;
  // The shortcut is shown only while something is still asked.
  const asking = !!q && questionWords(q.state).pending;

  return (
    <div className={`win ${layout}`} ref={win}>
      {layout === "split" && (
        <List groups={p.groups} machine={p.machine} openId={p.openId} find={find} finding={finding} onFind={setFind} onFinding={setFinding}
          onOpen={p.onOpen} now={now} />
      )}
      {/* One button for both layouts, at one place in the window, so it is under the pointer again after a press. */}
      <button tabIndex={0} className="tool side" onClick={() => setLayout(layout === "split" ? "focus" : "split")} aria-expanded={layout === "split"}
        aria-label={layout === "split" ? "Hide the list" : "Show the list"} title={layout === "split" ? "Hide the list (⌘\\)" : "Show the list (⌘\\)"} aria-keyshortcuts="Meta+Backslash">
        <Icon name="side" />
      </button>
      <main className="sheet" aria-labelledby={c ? "page-title" : undefined} aria-label={c ? undefined : "Start"}>
        <header className="head" data-tauri-drag-region>
          {c && (
            <>
              <span className="crumb">
                <PMark mark={c.head.projectMark} />
                {c.head.projectName && <><span className="proj">{c.head.projectName}</span><span className="sl" aria-hidden="true">/</span></>}
                <h1 id="page-title">{c.head.title}</h1>
              </span>
              <span className="who"><AMark agent={c.head.agent} />{c.head.agent}</span>
            </>
          )}
        </header>
        <Banner machine={p.machine} />
        <div className={`body${paned ? " paned" : ""}`} ref={body}>
          {c && p.draft ? (
            <>
              <Talk
                {...(p.scope !== undefined ? { scope: p.scope } : {})}
                head={c.head}
                items={c.items}
                questions={c.questions}
                shown={paned ? page : null}
                covered={paned ? covered : NONE}
                paned={roomy}
                onPlate={onPlate}
                now={now}
                onPick={pick}
                onOlder={() => p.onOlder(c.head.id)}
                {...(p.onRetry ? { onRetry: p.onRetry } : {})}
                {...(p.refind ? { refind: p.refind } : {})}
                plate={!paned ? plate : null}
                composer={
                  <Composer
                    agent={c.head.agent}
                    draft={p.draft}
                    conflict={p.conflict}
                    asking={asking}
                    onChange={(t) => p.onDraft(c.head.id, t)}
                    onResolve={(k) => p.onResolve(c.head.id, k)}
                    onShowSaved={() => p.onShowSaved?.(c.head.id)}
                  />
                }
              />
              {paned && (
                <WorkPane
                  key={id ?? ""}
                  job={c.head.id}
                  picked={page === chosen}
                  pages={pages}
                  page={page ?? ""}
                  now={now}
                  onPage={pick}
                  onFile={pickAndShow}
                  patchOf={p.patchOf}
                  onNeedPatch={p.onNeedPatch}
                  patchKey={p.patchKey}
                  onClose={() => id && setClosed((s) => new Set(s).add(id))}
                  plate={plate}
                  plateRef={plateRef}
                  plateKey={q?.id ?? ""}
                />
              )}
            </>
          ) : (
            <Blank machine={p.machine} jobs={p.groups.reduce((n, g) => n + g.rows.length, 0)} waiting={needs.length} />
          )}
        </div>
      </main>
      {region}
    </div>
  );
}
