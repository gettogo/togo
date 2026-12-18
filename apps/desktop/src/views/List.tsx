import { useEffect, useLayoutEffect, useMemo, useRef, useState, type KeyboardEvent, type RefObject } from "react";
import { Icon, PMark } from "./Icons";
import { useRowLife, useRowMotion } from "./listMotion";
import { letGo, picture, placeIn, play, settle, type Picture } from "./motion";
import type { IndexRow, JobRow, Machine, ProjectGroup, ProjectMark } from "./props";
import { activeRow, moveRow } from "./rowCursor";
import { ago, machineText, plural, rowState } from "./words";

export interface ListProps {
  readonly groups: readonly ProjectGroup[];
  readonly machine: Machine;
  /** The job shown on the sheet. */
  readonly openId: string | null;
  readonly find: string;
  /** The find field shows while this is true or while it holds text. */
  readonly finding: boolean;
  readonly onFind: (text: string) => void;
  readonly onFinding: (on: boolean) => void;
  readonly onOpen: (id: string) => void;
  readonly onHide: () => void;
  readonly now: number;
}

interface Placed {
  readonly row: IndexRow;
  readonly project: string | null;
  readonly mark: ProjectMark | null;
}

type SectionId = "need" | "running" | "recent";
const TITLES: Record<SectionId, string> = { need: "Needs you", running: "Running", recent: "Recent" };
/** Recent work beyond this folds away until asked for; waiting and running work never does. */
const RECENT_SHOWN = 8;

const isJob = (r: IndexRow): r is JobRow => !r.unreadable;

function sectionOf(r: IndexRow): SectionId {
  if (!isJob(r)) return "recent";
  if (r.attention === "needs") return "need";
  if (r.attention === "working" || r.attention === "waiting") return "running";
  return "recent";
}

function matches(p: Placed, q: string): boolean {
  if (!q) return true;
  if (!isJob(p.row)) return false;
  const t = q.toLocaleLowerCase();
  return [p.row.title, p.row.agent, p.row.line, p.project ?? ""].some((s) => s.toLocaleLowerCase().includes(t));
}

// Newest first within a section; ties keep a fixed order.
const newest = (a: Placed, b: Placed) => {
  const ta = isJob(a.row) ? Date.parse(a.row.updatedAt) || 0 : 0;
  const tb = isJob(b.row) ? Date.parse(b.row.updatedAt) || 0 : 0;
  return tb - ta || a.row.id.localeCompare(b.row.id);
};

export function List(p: ListProps) {
  const [unfolded, setUnfolded] = useState(false);
  // Focus is tracked by row ID, so rows arriving above never move it.
  const [cursor, setCursor] = useState<string | null>(p.openId);
  const list = useRef<HTMLDivElement>(null);
  const findRef = useRef<HTMLInputElement>(null);
  const showFind = p.finding || p.find !== "";

  const placed = useMemo(
    () => p.groups.flatMap((g) => g.rows.map((row): Placed => ({ row, project: g.name, mark: g.mark }))),
    [p.groups],
  );
  const sections = useMemo(() => {
    const out: { id: SectionId; rows: Placed[]; folded: number; total: number }[] = [];
    for (const id of ["need", "running", "recent"] as const) {
      const all = placed.filter((x) => sectionOf(x.row) === id && matches(x, p.find)).sort(newest);
      const cut = id === "recent" && !p.find && !unfolded && all.length > RECENT_SHOWN;
      // The open job always stays in sight.
      const rows = cut ? all.filter((x, i) => i < RECENT_SHOWN || x.row.id === p.openId) : all;
      if (all.length) out.push({ id, rows, folded: all.length - rows.length, total: all.length });
    }
    return out;
  }, [placed, p.find, unfolded, p.openId]);
  const order = useMemo(() => sections.flatMap((s) => s.rows.map((x) => x.row.id)), [sections]);
  const active = activeRow(order, cursor, p.openId);
  // Which rows wait matters as much as their order: a row can start to wait in place.
  const watched = useMemo(() => sections.flatMap((s) => s.rows.map((x) => `${s.id}:${x.row.id}`)).join("\n"), [sections]);

  // A row the keyboard is on keeps the focus through any change of the list,
  // also if its element had to be made again.
  const held = typeof document !== "undefined" ? (document.activeElement as HTMLElement | null)?.closest?.("[data-row]")?.getAttribute("data-row") ?? null : null;
  const holding = useRef<string | null>(null);
  holding.current = held && list.current?.contains(document.activeElement) ? held : null;
  useLayoutEffect(() => {
    const id = holding.current;
    if (!id || document.activeElement?.getAttribute("data-row") === id) return;
    list.current?.querySelector<HTMLElement>(`[data-row="${CSS.escape(id)}"]`)?.focus({ preventScroll: true });
  });

  useEffect(() => { if (p.finding) findRef.current?.focus(); }, [p.finding]);

  // A row whose words change height moves the rows under it as well.
  const shape = useMemo(() => sections.flatMap((s) => s.rows.map((x) => `${s.id}:${x.row.id}:${isJob(x.row) ? `${x.row.line}\u0000${x.row.title}` : ""}`)).join("\n"), [sections]);
  useRowMotion(list, shape);
  useFindMotion(list, showFind);

  const focusRow = (id: string | undefined) => {
    if (!id) return;
    setCursor(id);
    list.current?.querySelector<HTMLElement>(`[data-row="${CSS.escape(id)}"]`)?.focus();
  };

  const onListKey = (e: KeyboardEvent) => {
    const to = moveRow(order, active, e.key);
    if (to === null) return;
    e.preventDefault();
    if (to === "find") { if (showFind) findRef.current?.focus(); }
    else focusRow(to);
  };

  const onFindKey = (e: KeyboardEvent<HTMLInputElement>) => {
    // A key that ends what an input method composes belongs to the text, not to the list.
    if (e.nativeEvent.isComposing || e.keyCode === 229) return;
    if (e.key === "ArrowDown" || (e.key === "Enter" && order.length)) {
      e.preventDefault();
      if (e.key === "Enter") p.onOpen(order[0]!);
      focusRow(e.key === "Enter" ? order[0] : active ?? order[0]);
    } else if (e.key === "Escape") {
      e.preventDefault();
      if (p.find) p.onFind("");
      else { p.onFinding(false); focusRow(active ?? undefined); }
    }
  };

  return (
    <nav className="list" aria-label="Jobs">
      <div className="bar" data-tauri-drag-region>
        <button tabIndex={0} className="tool" onClick={p.onHide} aria-label="Hide the list" title="Hide the list (⌘\)" aria-keyshortcuts="Meta+Backslash">
          <Icon name="side" />
        </button>
        <button tabIndex={0} className="tool" onClick={() => p.onFinding(!showFind)} aria-pressed={showFind} aria-label="Find a job" title="Find a job (⌘F)" aria-keyshortcuts="Meta+F">
          <Icon name="search" />
        </button>
      </div>
      {showFind && (
        <label className="find">
          <Icon name="search" />
          <input
            ref={findRef}
            type="search"
            value={p.find}
            onChange={(e) => p.onFind(e.target.value)}
            onKeyDown={onFindKey}
            onBlur={() => { if (!p.find) p.onFinding(false); }}
            placeholder="Find a job"
            aria-label="Find a job"
            aria-controls="job-list"
            spellCheck={false}
            autoComplete="off"
          />
        </label>
      )}
      {/* Headings and rows are siblings in one run, so a job that moves to another section keeps its element, and the focus with it. */}
      <div className="rows" id="job-list" ref={list} onKeyDown={onListKey}>
        {sections.flatMap((s) => [
          <h2 key={`h-${s.id}`} className={`sec-${s.id}`} data-flip={`h-${s.id}`}>
            {TITLES[s.id]}
            {s.id !== "recent" && <span>{s.total}</span>}
          </h2>,
          ...s.rows.map((x) => (
            <Row key={x.row.id} x={x} need={s.id === "need"} open={x.row.id === p.openId} tab={x.row.id === active} now={p.now} onOpen={p.onOpen} onFocus={setCursor} />
          )),
          ...(s.id === "recent" && (s.folded > 0 || (unfolded && s.total > RECENT_SHOWN)) && !p.find ? [
            <button key="fold" tabIndex={0} className="fold" data-flip="fold" aria-expanded={unfolded} onClick={() => setUnfolded((u) => !u)}>
              {unfolded ? "Show fewer" : `Show ${s.folded} more`}
            </button>,
          ] : []),
        ])}
        {!sections.length && <p className="empty">{p.find ? "No job with that name." : "No jobs on this machine yet."}</p>}
      </div>
      <Below list={list} deps={watched} />
      <footer>
        <Icon name="mac" />
        <b>{p.machine.name}</b>
        <span className="state" role="status">
          {p.machine.phase === "following" ? <span className="sr">Connected</span> : <span>{machineText(p.machine)}</span>}
          <i className={`conn ${p.machine.phase}`} aria-hidden="true" />
        </span>
      </footer>
    </nav>
  );
}

function Row({ x, need, open, tab, now, onOpen, onFocus }: { x: Placed; need: boolean; open: boolean; tab: boolean; now: number; onOpen: (id: string) => void; onFocus: (id: string) => void }) {
  const r = x.row;
  if (!isJob(r)) {
    return (
      <button className="row quiet" data-row={r.id} data-flip={r.id} tabIndex={tab ? 0 : -1} aria-disabled="true" onFocus={() => onFocus(r.id)}>
        <PMark mark={null} />
        <span className="row-t"><b>This job could not be read</b><small><span>It will show again after a refresh.</span></small></span>
      </button>
    );
  }
  // A waiting row leads with what is asked; the rest lead with the job.
  const lead = need && r.line ? r.line : r.title;
  const el = useRef<HTMLButtonElement>(null);
  useRowLife(el, lead, need, r.attention === "working" ? r.updatedAt : null);
  const sub = need ? [r.waiting > 1 ? plural(r.waiting, "question", "questions") : null, x.project, r.agent] : [rowState(r), r.agent];
  const failed = r.attention === "failed";
  return (
    <button
      ref={el}
      className={`row${need ? " needs" : " quiet"}${open ? " open" : ""}`}
      data-row={r.id}
      data-flip={r.id}
      tabIndex={tab ? 0 : -1}
      aria-current={open ? "page" : undefined}
      onClick={() => onOpen(r.id)}
      onFocus={() => onFocus(r.id)}
    >
      {/* The sheet's own surface, run in under the open row. */}
      <span className="join" aria-hidden="true"><span /></span>
      <PMark mark={x.mark} />
      <span className="row-t">
        <b>{lead}</b>
        <small>
          <span>
            {sub.filter(Boolean).map((s, i) => (
              <span key={i} className={i === 0 && failed ? "bad" : undefined}>{i ? " · " : ""}{s}</span>
            ))}
            {need && r.line && r.line !== r.title && <span className="sr">. {r.title}</span>}
          </span>
          <time dateTime={r.updatedAt}>{ago(r.updatedAt, now)}</time>
        </small>
      </span>
    </button>
  );
}

/** Points to waiting jobs scrolled out of sight, so none is missed on a busy day. */
function Below({ list, deps }: { list: RefObject<HTMLDivElement | null>; deps: string }) {
  const [out, setOut] = useState({ above: [] as string[], below: [] as string[] });
  useEffect(() => {
    const root = list.current;
    if (!root || typeof IntersectionObserver === "undefined") return;
    const seen = new Map<string, "in" | "above" | "below">();
    const io = new IntersectionObserver((entries) => {
      for (const e of entries) {
        const id = (e.target as HTMLElement).dataset.row!;
        const rootTop = e.rootBounds?.top ?? 0;
        // A row only partly in sight counts as out of sight: its words may be cut.
        seen.set(id, e.intersectionRatio >= 0.98 ? "in" : e.boundingClientRect.top < rootTop ? "above" : "below");
      }
      const above: string[] = [];
      const below: string[] = [];
      seen.forEach((v, k) => (v === "above" ? above.push(k) : v === "below" ? below.push(k) : null));
      setOut({ above, below });
    // The faded band at the foot is not counted as seen.
    }, { root, threshold: [0, 0.5, 0.98], rootMargin: "0px 0px -24px 0px" });
    root.querySelectorAll<HTMLElement>(".row.needs").forEach((el) => io.observe(el));
    return () => io.disconnect();
  }, [list, deps]);

  const go = (id: string | undefined) => {
    const el = id ? list.current?.querySelector<HTMLElement>(`[data-row="${CSS.escape(id)}"]`) : null;
    el?.scrollIntoView({ block: "nearest" });
  };
  return (
    <>
      {out.above.length > 0 && (
        <button tabIndex={0} className="more" onClick={() => go(out.above[out.above.length - 1])}>
          {plural(out.above.length, "more needs you", "more need you")} above
        </button>
      )}
      {out.below.length > 0 && (
        <button tabIndex={0} className="more" onClick={() => go(out.below[0])}>
          {plural(out.below.length, "more needs you", "more need you")} below
        </button>
      )}
    </>
  );
}

/**
 * The find field: it fades in above the rows, which glide down to make
 * room, and fades where it stood when it goes while the rows glide back.
 */
function useFindMotion(rows: RefObject<HTMLDivElement | null>, shown: boolean): void {
  const seen = useRef(shown);
  const before = useRef<{ top: number; field: Picture | null } | null>(null);
  if (shown !== seen.current) {
    const r = rows.current;
    const nav = r?.parentElement;
    before.current = r && nav ? { top: placeIn(r, nav).y, field: shown ? null : picture(nav.querySelector(".find"), nav) } : null;
    seen.current = shown;
  }
  useLayoutEffect(() => {
    const b = before.current;
    const r = rows.current;
    const nav = r?.parentElement;
    before.current = null;
    if (!b || !r || !nav) return;
    settle([r]);
    const dy = b.top - placeIn(r, nav).y;
    if (Math.abs(dy) > 0.5) play(r, { y: dy }, { dur: "--m-move" });
    letGo(b.field, nav, { opacity: 0, y: -4 }, {}, 1);
  }, [shown, rows]);
}
