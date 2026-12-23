import { useEffect, useLayoutEffect, useRef, useState, type ReactNode, type RefObject } from "react";
import type { FilePatch } from "../data/patch";
import { Command } from "./Command";
import { Icon } from "./Icons";
import { useCount } from "./listMotion";
import { letGo, picture, play, type Picture } from "./motion";
import type { LineItem, Work } from "./props";
import { Hunks } from "./Hunks";
import { Counts, commonDir, iconFor, stepState } from "./StepRows";
import { changed, isLive } from "./steps";
import { lasting } from "./words";

// The work pane, one step down from the conversation. It shows what the
// record holds: a step's command and the last part of its output, and the
// files a run changed with their exact counts. A file whose changed lines
// the helper has read opens to them. A page is a step with something to
// show, or the run's changes; the pager walks them in order.

/** The changed lines of a file as the helper read them: there, still being read, or not offered. */
export type PatchOf = (workId: string, path: string) => FilePatch | "reading" | undefined;

export type NeedPatch = (workId: string, path: string) => void;
/** Names the change and revision behind a file's lines, so another one in its place is asked for anew. */
export type PatchKey = (workId: string, path: string) => string | undefined;

export type Page = { readonly kind: "work"; readonly work: Work } | { readonly kind: "changes"; readonly works: readonly Work[] };
export const CHANGES = "changes";

const hasContent = (w: Work) => !!(w.input || w.output || w.files.length);

/** Every page this conversation has, oldest first, the run's changes last. */
export function pagesOf(items: readonly LineItem[], runId: string | null): Page[] {
  const works = items.flatMap((it) => (it.kind === "work" ? [it] : []));
  const pages: Page[] = works.filter((it) => hasContent(it.work)).map((it) => ({ kind: "work", work: it.work }));
  // The run's changes are the files of steps recorded as done; a proposed or refused change is not one.
  const done = runId ? works.filter((it) => it.runId === runId && changed(it.work)).map((it) => it.work) : [];
  if (done.length > 1) pages.push({ kind: "changes", works: done });
  return pages;
}

/** The page the pane opens on when the reader has not chosen one: what the current run is doing or has changed. */
export function defaultPage(items: readonly LineItem[], pages: readonly Page[], runId: string | null, shownBelow: string | null = null): string | null {
  if (!runId) return null;
  const mine = items.flatMap((it) => (it.kind === "work" && it.runId === runId ? [it.work] : []));
  const last = mine[mine.length - 1];
  // A step the question at the foot already shows running is not shown above it again.
  if (last && isLive(last) && last.input && last.id !== shownBelow) return last.id;
  if (pages.some((p) => p.kind === "changes")) return CHANGES;
  const shown = mine.filter(hasContent);
  return shown[shown.length - 1]?.id ?? null;
}

export const pageId = (p: Page): string => (p.kind === "work" ? p.work.id : CHANGES);

/** The steps whose changed files a page lists. */
export const coveredBy = (p: Page | undefined): ReadonlySet<string> =>
  new Set(!p ? [] : p.kind === "changes" ? p.works.map((w) => w.id) : changed(p.work) ? [p.work.id] : []);

export interface WorkProps {
  readonly job: string;
  readonly picked: boolean;
  readonly pages: readonly Page[];
  readonly page: string;
  readonly now: number;
  readonly onPage: (id: string) => void;
  /** Leads from a changed file to the step that recorded it. */
  readonly onFile: (workId: string) => void;
  readonly patchOf?: PatchOf | undefined;
  /** Says a row shows, or is about to show, lines that are still being read. */
  readonly onNeedPatch?: NeedPatch | undefined;
  readonly patchKey?: PatchKey | undefined;
  /** Closes the pane; a question at its foot then stands at the conversation's foot. */
  readonly onClose?: () => void;
  readonly plate: ReactNode;
  readonly plateRef: RefObject<HTMLElement | null>;
  /** Changes when another question takes the foot, so the pane measures it again. */
  readonly plateKey: string;
}

export function WorkPane({ job, picked, pages, page, now, onPage, onFile, patchOf, onNeedPatch, patchKey, onClose, plate, plateRef, plateKey }: WorkProps) {
  const pane = useRef<HTMLElement>(null);
  const scroll = useRef<HTMLDivElement>(null);
  const at = pages.findIndex((p) => pageId(p) === page);
  const p = pages[at] ?? null;
  useWholeLines(pane, scroll, plateRef, `${page}\u0000${plateKey}`);
  // A new page starts at its top.
  useEffect(() => { if (scroll.current) scroll.current.scrollTop = 0; }, [page]);
  // Two unrelated jobs can both have a page named "changes". Only
  // an explicit choice within one job moves the strip and its counter.
  const lastJob = useRef(job);
  const turn = picked && lastJob.current === job;
  useLayoutEffect(() => { lastJob.current = job; }, [job]);
  usePageMotion(pane, pages, page, turn);
  const slot = useRef<HTMLSpanElement>(null);
  useCount(slot, at + 1, turn);

  const head = p === null ? null : p.kind === "work" ? workHead(p.work, now) : changesHead(p.works);
  return (
    <section className="work" id="work" ref={pane} aria-label="Work">
      {p && head && (
        <div className="work-h">
          <Icon name={head.icon} />
          <h2>{head.title}</h2>
          {head.sub}
          <span className="pager">
            {pages.length > 1 && (
              <>
                <button tabIndex={0} className="tool" disabled={at <= 0} onClick={() => onPage(pageId(pages[at - 1]!))} aria-label="Previous step" title="Previous step">
                  <Icon name="left" />
                </button>
                <span key={job} className="position" data-turn={turn || undefined} aria-label={`Step ${at + 1} of ${pages.length}`}>
                  <span className="digit" ref={slot}><span>{at + 1}</span></span> / {pages.length}
                  <i aria-hidden="true" style={{ transform: `translateX(${100 * at / (pages.length - 1)}%)` }} />
                </span>
                <button tabIndex={0} className="tool" disabled={at >= pages.length - 1} onClick={() => onPage(pageId(pages[at + 1]!))} aria-label="Next step" title="Next step">
                  <Icon name="right" />
                </button>
              </>
            )}
            {onClose && (
              <button tabIndex={0} className="tool" onClick={onClose} aria-label="Close the work pane" title="Close the work pane">
                <Icon name="x" />
              </button>
            )}
          </span>
        </div>
      )}
      <div className="work-scroll" ref={scroll} tabIndex={p ? 0 : -1} aria-label={p ? head?.title : undefined}>
        <div className="work-body">
          {p?.kind === "work" && <WorkBody w={p.work} onFile={onFile} patchOf={patchOf} onNeedPatch={onNeedPatch} patchKey={patchKey} />}
          {p?.kind === "changes" && <Files key={page} works={p.works} onFile={onFile} patchOf={patchOf} onNeedPatch={onNeedPatch} patchKey={patchKey} />}
        </div>
      </div>
      {plate}
    </section>
  );
}

function workHead(w: Work, now: number) {
  const st = stepState(w);
  const took = isLive(w) ? lasting(w.startedAt, null, now) : lasting(w.startedAt, w.endedAt);
  const sub = st ? `${st.text}${st.tone === "live" && took ? `, ${took}` : ""}` : took;
  return { icon: iconFor(w), title: w.title, sub: sub ? <span className={`sub${st?.tone ? ` ${st.tone}` : ""}`}>{sub}</span> : null };
}

function changesHead(works: readonly Work[]) {
  const files = works.flatMap((w) => w.files);
  const dir = commonDir(files.map((f) => f.path));
  const add = files.reduce((n, f) => n + f.add, 0);
  const del = files.reduce((n, f) => n + f.del, 0);
  return {
    icon: "diff" as const,
    title: "Changes",
    sub: (
      <>
        <span className="sub mono">{dir}</span>
        <span className="counts mono"><Counts add={add} del={del} /></span>
      </>
    ),
  };
}

// Only what the record calls a command is set as one; a path, an address or a short subject is said plainly.
const runsCommand = (w: Work) => w.inputKind === "command";

function WorkBody({ w, onFile, patchOf, onNeedPatch, patchKey }: { w: Work; onFile: (id: string) => void; patchOf?: PatchOf | undefined; onNeedPatch?: NeedPatch | undefined; patchKey?: PatchKey | undefined }) {
  const lines = w.output ? w.output.replace(/\n$/, "").split("\n") : [];
  return (
    <>
      {w.input && (runsCommand(w) ? (
        <div className="wcmd"><Command text={w.input} label="Command" /></div>
      ) : (
        <p className="fr-note mono">{w.input}</p>
      ))}
      {lines.length > 0 && (
        <div className="out" role="log" aria-label="Output, last part">
          {lines.map((l, i) => <div className="ol" key={i}>{l}</div>)}
        </div>
      )}
      {!lines.length && !w.files.length && (
        <p className="empty-out">{isLive(w) ? "The output shows when the step ends." : "No output was recorded."}</p>
      )}
      {w.files.length > 0 && <Files key={w.id} works={[w]} onFile={onFile} patchOf={patchOf} onNeedPatch={onNeedPatch} patchKey={patchKey} inStep />}
    </>
  );
}

// Under a step: changed only when the step is recorded as done; otherwise what it wanted, or that nothing changed.
function fileWords(w: Work, n: number): string {
  const files = n === 1 ? "1 file" : `${n} files`;
  if (changed(w)) return `${files} changed`;
  return isLive(w) ? `Wants to change ${files}` : `Not changed: ${files}`;
}

const LANG: Record<string, string> = {
  ts: "TS", tsx: "TSX", js: "JS", jsx: "JSX", mjs: "JS", md: "MD", go: "GO", rs: "RS", py: "PY", rb: "RB", swift: "SW",
  json: "JSON", css: "CSS", html: "HTML", yml: "YML", yaml: "YML", toml: "TOML", sh: "SH", sql: "SQL", kt: "KT", java: "JAVA",
};
/** Said above a file's lines: they are not one step's work alone. */
export const FOLDER_WIDE = "Every uncommitted change to this file in the folder.";

const langOf = (path: string) => LANG[path.split(".").pop()?.toLowerCase() ?? ""] ?? "";

function Files({ works, onFile, patchOf, onNeedPatch, patchKey, inStep = false }: { works: readonly Work[]; onFile: (id: string) => void; patchOf?: PatchOf | undefined; onNeedPatch?: NeedPatch | undefined; patchKey?: PatchKey | undefined; inStep?: boolean }) {
  const files = works.flatMap((w) => w.files.map((f) => ({ ...f, work: w.id, key: `${w.id}\u0000${f.path}`, patch: changed(w) ? patchOf?.(w.id, f.path) : undefined })));
  const dir = commonDir(files.map((f) => f.path));
  const add = files.reduce((n, f) => n + f.add, 0);
  const del = files.reduce((n, f) => n + f.del, 0);
  // A lone file with its lines read shows them at once; among several the reader opens the one wanted.
  const [open, setOpen] = useState<ReadonlySet<string>>(() => new Set(files.length === 1 && files[0]!.patch ? [files[0]!.key] : []));
  const turn = (key: string) => setOpen((s) => { const n = new Set(s); if (!n.delete(key)) n.add(key); return n; });
  // Lines are read for the rows that show them: an open one, and a lone file. Asked once each time such a row
  // comes up, and again when another change or revision stands behind it.
  const wanted = files.filter((f) => f.patch === "reading" && (files.length === 1 || open.has(f.key)));
  const need = wanted.map((f) => `${f.key}\u0000${patchKey?.(f.work, f.path) ?? ""}`).join("\u0001");
  useEffect(() => { for (const f of wanted) onNeedPatch?.(f.work, f.path); }, [need, onNeedPatch]);
  return (
    <div className="sect">
      {/* On the run's changes the pane's head already says it; under a step, a line of its own. */}
      {inStep && <p className="sect-h"><b>{fileWords(works[0]!, files.length)}</b>{changed(works[0]!) && <small><Counts add={add} del={del} /></small>}</p>}
      <ul className="files">
        {files.map((f) => {
          const rel = dir && f.path.startsWith(`${dir}/`) ? f.path.slice(dir.length + 1) : f.path;
          const cut = rel.lastIndexOf("/");
          const shown = !!f.patch && open.has(f.key);
          const cells = (
            <>
              {f.patch ? <svg className="tw" viewBox="0 0 10 10" aria-hidden="true"><path d="M3.5 1.5 7 5 3.5 8.5" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" /></svg>
                : <span className="lang" aria-hidden="true">{langOf(f.path)}</span>}
              <span className="p">{cut >= 0 ? rel.slice(0, cut + 1) : ""}<b>{rel.slice(cut + 1)}</b></span>
              <small className="add">{f.add > 0 ? `+${f.add}` : ""}</small>
              <small className="del">{f.del > 0 ? `−${f.del}` : ""}</small>
            </>
          );
          // Some agents report only the path. The folder's diff cannot tell us the step's counts.
          const said = f.add || f.del ? `${f.path}, ${f.add} added, ${f.del} removed` : f.path;
          return (
            <li data-file-step={f.work} className={f.patch ? (shown ? "has open" : "has") : undefined} key={f.key}>
              {f.patch ? (
                <button tabIndex={0} className="fr" title={f.path} aria-expanded={shown} onClick={() => turn(f.key)} aria-label={`${said}. ${shown ? "Hide" : "Show"} the changed lines`}>{cells}</button>
              ) : inStep ? <div className="fr" title={f.path}>{cells}</div> : (
                <button tabIndex={0} className="fr" title={f.path} onClick={() => onFile(f.work)} aria-label={`${said}. Show the step`}>{cells}</button>
              )}
              {shown && (f.patch === "reading" ? <p className="fr-note">Reading the changed lines.</p> : (
                <>
                  {/* The lines are the folder's, read after the run; the counts on the row are the step's own. */}
                  <p className="fr-note whose">{FOLDER_WIDE}</p>
                  <Hunks file={f.patch as FilePatch} />
                </>
              ))}
            </li>
          );
        })}
      </ul>
    </div>
  );
}

// The pages are a strip the pane moves along: the next page comes in from
// the side the pager points to and pushes the page it replaces out the
// other side, as one piece. A page chosen with no order between (the first
// one, or none) just takes the place.
function usePageMotion(pane: RefObject<HTMLElement | null>, pages: readonly Page[], page: string, turn: boolean) {
  const last = useRef(page);
  const old = useRef<Picture | null>(null);
  if (turn && last.current !== page && pane.current) {
    const sc = pane.current.querySelector(".work-scroll");
    old.current = picture(sc?.querySelector(".work-body"), sc, { dur: "--m-move" });
  }
  useLayoutEffect(() => {
    const was = last.current;
    last.current = page;
    const pic = old.current;
    old.current = null;
    const sc = pane.current?.querySelector<HTMLElement>(".work-scroll");
    const body = sc?.querySelector<HTMLElement>(".work-body");
    if (!sc || !body) return;
    if (!turn) {
      sc.querySelectorAll(":scope > .ghost").forEach((el) => el.remove());
      body.getAnimations?.().forEach((a) => a.cancel());
      return;
    }
    if (was === page) return;
    const from = pages.findIndex((p) => pageId(p) === was);
    const to = pages.findIndex((p) => pageId(p) === page);
    if (from < 0 || to < 0 || !pic) return;
    const w = sc.clientWidth * (to > from ? 1 : -1);
    // The new page starts at its top; the old one leaves from where it was read.
    pic.at.y -= sc.scrollTop;
    sc.scrollTop = 0;
    letGo(pic, sc, { x: -w, opacity: 1 }, { dur: "--m-move", ease: "--ease-move" });
    play(body, { x: w }, { dur: "--m-move", ease: "--ease-move" });
  }, [pane, pages, page, turn]);
}

// Lines end whole: a line the question or the pinned name half covers is
// hidden until it can show whole. The mask follows each scroll and resize.
function useWholeLines(pane: RefObject<HTMLElement | null>, scroll: RefObject<HTMLDivElement | null>, plate: RefObject<HTMLElement | null>, key: string) {
  useEffect(() => {
    const sc = scroll.current;
    const pn = pane.current;
    if (!sc || !pn) return;
    let frame = 0;
    const edge = () => {
      frame = 0;
      const pl = plate.current;
      const room = pl ? pl.offsetHeight + 16 : 16;
      pn.style.setProperty("--plate-room", `${room}px`);
      const cr = sc.getBoundingClientRect();
      const limit = pl ? Math.min(cr.height, pl.getBoundingClientRect().top - cr.top) : cr.height;
      // What is held at the top: a step's heading, or the row of the open file being read.
      const pin = sc.scrollTop > 0 ? [...sc.querySelectorAll<HTMLElement>(".sect-h, li.open > .fr")].find((el) => Math.abs(el.getBoundingClientRect().top - cr.top) < 1) : undefined;
      const pinned = pin ? Math.max(0, pin.getBoundingClientRect().bottom - cr.top) : 0;
      let T = pinned, B = 0;
      sc.querySelectorAll<HTMLElement>(".ol, .dl, .fr, .sect-h, .empty-out, .fr-note, .wcmd").forEach((l) => {
        const r = l.getBoundingClientRect();
        const t = r.top - cr.top, b = r.bottom - cr.top;
        if (pinned && t < pinned - 0.5 && b > pinned + 0.5 && l !== pin) T = Math.max(T, b);
        if (b <= limit + 0.5) B = Math.max(B, b);
      });
      if (B === 0) B = limit;
      const m = `linear-gradient(to bottom, #000 ${pinned}px, transparent ${pinned}px, transparent ${T}px, #000 ${T}px, #000 ${B}px, transparent ${B}px)`;
      sc.style.setProperty("-webkit-mask-image", m);
      sc.style.setProperty("mask-image", m);
    };
    const ask = () => { if (!frame) frame = requestAnimationFrame(edge); };
    edge();
    sc.addEventListener("scroll", ask, { passive: true });
    const ro = typeof ResizeObserver === "undefined" ? null : new ResizeObserver(ask);
    ro?.observe(sc);
    if (plate.current) ro?.observe(plate.current);
    // Output that grows while the page is open moves the edge as well.
    const body = sc.querySelector(".work-body");
    if (body) ro?.observe(body);
    return () => { sc.removeEventListener("scroll", ask); ro?.disconnect(); if (frame) cancelAnimationFrame(frame); };
  }, [pane, scroll, plate, key]);
}
