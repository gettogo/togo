import { useEffect, useMemo, useRef, useState, type KeyboardEvent, type RefObject } from "react";
import { Mark } from "./Icon";
import { activeRow, moveRow } from "./rowCursor";
import type { IndexRow, JobRow, Machine, ProjectGroup } from "./props";
import { machineText, plural, stateText } from "./words";

export interface IndexProps {
  readonly groups: readonly ProjectGroup[];
  readonly machine: Machine;
  /** The job shown on the page. */
  readonly openId: string | null;
  readonly find: string;
  readonly onFind: (text: string) => void;
  readonly onOpen: (id: string) => void;
}

const isJob = (r: IndexRow): r is JobRow => !r.unreadable;

function matches(row: IndexRow, q: string): boolean {
  if (!q) return true;
  if (!isJob(row)) return false;
  const t = q.toLocaleLowerCase();
  return row.title.toLocaleLowerCase().includes(t) || row.agent.toLocaleLowerCase().includes(t);
}

/** Rows the list shows: finished work folds away, waiting work never does. */
function visibleRows(g: ProjectGroup, find: string, open: boolean, openId: string | null): { rows: IndexRow[]; folded: number } {
  const hits = g.rows.filter((r) => matches(r, find));
  if (find || open) return { rows: hits, folded: 0 };
  const rows = hits.filter((r) => !isJob(r) || r.attention !== "finished" || r.id === openId);
  return { rows, folded: hits.length - rows.length };
}

export function Index({ groups, machine, openId, find, onFind, onOpen }: IndexProps) {
  const [unfolded, setUnfolded] = useState<ReadonlySet<string>>(new Set());
  // Focus is tracked by row ID, so rows arriving above never move it.
  const [cursor, setCursor] = useState<string | null>(openId);
  const list = useRef<HTMLDivElement>(null);
  const findRef = useRef<HTMLInputElement>(null);

  const shown = useMemo(
    () => groups.map((g) => ({ g, ...visibleRows(g, find, unfolded.has(g.id), openId) })).filter((x) => x.rows.length || (!find && x.folded)),
    [groups, find, unfolded, openId],
  );
  const order = useMemo(() => shown.flatMap((x) => x.rows.map((r) => r.id)), [shown]);
  const active = activeRow(order, cursor, openId);
  const waiting = groups.reduce((n, g) => n + g.rows.filter((r) => isJob(r) && r.attention === "needs").length, 0);

  const focusRow = (id: string | undefined) => {
    if (!id) return;
    setCursor(id);
    list.current?.querySelector<HTMLElement>(`[data-row="${CSS.escape(id)}"]`)?.focus();
  };

  const onListKey = (e: KeyboardEvent) => {
    const to = moveRow(order, active, e.key);
    if (to === null) return;
    e.preventDefault();
    if (to === "find") findRef.current?.focus();
    else focusRow(to);
  };

  const onFindKey = (e: KeyboardEvent<HTMLInputElement>) => {
    if (e.key === "ArrowDown" || (e.key === "Enter" && order.length)) {
      e.preventDefault();
      if (e.key === "Enter") onOpen(order[0]!);
      focusRow(e.key === "Enter" ? order[0] : active ?? order[0]);
    } else if (e.key === "Escape" && find) {
      e.preventDefault();
      onFind("");
    }
  };

  return (
    <nav className="idx" aria-label="Jobs">
      <div className="ihd" data-tauri-drag-region />
      <div className="ibrand">
        <span className="brand"><Mark lit={waiting > 0} /><b>Togo</b></span>
        {waiting > 0 && <span className="tally" aria-hidden="true"><b>{waiting}</b> need you</span>}
      </div>
      <input
        ref={findRef}
        className="find"
        type="search"
        value={find}
        onChange={(e) => onFind(e.target.value)}
        onKeyDown={onFindKey}
        placeholder="Find"
        aria-label="Find a job"
        aria-keyshortcuts="Meta+F Control+F"
        aria-controls="job-list"
        spellCheck={false}
        autoComplete="off"
      />
      <div className="ilist" id="job-list" ref={list} onKeyDown={onListKey}>
        {shown.map(({ g, rows, folded }) => (
          <section key={g.id} aria-labelledby={`p-${g.id}`}>
            <h2 id={`p-${g.id}`}>
              <span>{g.name ?? "Project without a name"}</span>
              {(folded > 0 || unfolded.has(g.id)) && !find && (
                <button
                  className="fin"
                  aria-expanded={unfolded.has(g.id)}
                  onClick={() => setUnfolded((s) => toggle(s, g.id))}
                >
                  {unfolded.has(g.id) ? "Fold finished" : `${folded} finished`}
                </button>
              )}
            </h2>
            {rows.map((r) => (
              <Row key={r.id} row={r} open={r.id === openId} tab={r.id === active} onOpen={onOpen} onFocus={setCursor} />
            ))}
          </section>
        ))}
        {!shown.length && <p className="quiet empty">{find ? "No job with that name." : "No jobs on this machine yet."}</p>}
        <Below list={list} deps={order.join("\n")} />
      </div>
      <div className={`mach ${machine.phase}`} role="status">
        <b>{machine.name}</b>
        <span>{machineText(machine)}</span>
      </div>
    </nav>
  );
}

function toggle(s: ReadonlySet<string>, id: string): Set<string> {
  const n = new Set(s);
  if (n.has(id)) n.delete(id);
  else n.add(id);
  return n;
}

function Row({ row, open, tab, onOpen, onFocus }: { row: IndexRow; open: boolean; tab: boolean; onOpen: (id: string) => void; onFocus: (id: string) => void }) {
  if (!isJob(row)) {
    return (
      <button className="row unread" data-row={row.id} tabIndex={tab ? 0 : -1} aria-disabled="true" onFocus={() => onFocus(row.id)}>
        <span>This job could not be read</span>
        <small>It will show again after a refresh.</small>
      </button>
    );
  }
  const needs = row.attention === "needs";
  return (
    <button
      className={`row${open ? " on" : ""}${needs ? " needs" : ""} ${row.attention}`}
      data-row={row.id}
      tabIndex={tab ? 0 : -1}
      aria-current={open ? "page" : undefined}
      onClick={() => onOpen(row.id)}
      onFocus={() => onFocus(row.id)}
    >
      <span className="t">{needs ? <mark className="hl">{row.title}</mark> : row.title}</span>
      <small>
        {needs && <i className="ring" aria-hidden="true" />}
        {row.attention === "working" && <i className="pulse" aria-hidden="true" />}
        <span>{stateText(row)}</span>
        <span className="who"> · {row.agent}</span>
      </small>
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
    // The bottom band is where the pointer itself stands, so a row there is not counted as seen.
    }, { root, threshold: [0, 0.5, 0.98], rootMargin: "0px 0px -40px 0px" });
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
        <button className="more up" onClick={() => go(out.above[out.above.length - 1])}>
          <i className="ring" aria-hidden="true" />{plural(out.above.length, "more needs you", "more need you")} above
        </button>
      )}
      {out.below.length > 0 && (
        <button className="more down" onClick={() => go(out.below[0])}>
          <i className="ring" aria-hidden="true" />{plural(out.below.length, "more needs you", "more need you")} below
        </button>
      )}
    </>
  );
}
