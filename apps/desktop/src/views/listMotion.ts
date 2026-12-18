import { useLayoutEffect, useRef, type RefObject } from "react";
import { letGo, ms, picture, placeIn, play, playAll, settle, type Picture, type Pose } from "./motion";

// The list's motion: rows pushed along glide to their new place, rows that
// come or change places fade in, rows that go fade out where they stood, and the open job's
// ground glides from row to row instead of jumping.

type Seen = Map<string, { at: Picture["at"]; node: HTMLElement }>;

/** At most this many leaving rows are drawn fading; more would only cost frames. */
const GONE_DRAWN = 12;

function snap(root: HTMLElement): Seen {
  const out: Seen = new Map();
  for (const el of root.querySelectorAll<HTMLElement>("[data-flip]")) out.set(el.dataset.flip!, { at: placeIn(el, root), node: el });
  return out;
}

/**
 * Moves the list's rows and headings from where they were drawn to where
 * the new order puts them. `key` changes whenever the order or the rows do.
 */
export function useRowMotion(box: RefObject<HTMLElement | null>, key: string): void {
  const seen = useRef<string | null>(null);
  const before = useRef<Seen | null>(null);
  // Read in render, before the new order reaches the page.
  if (key !== seen.current) {
    if (seen.current !== null && box.current && ms("--m-move")) before.current = snap(box.current);
    seen.current = key;
  }
  useLayoutEffect(() => {
    const b = before.current;
    const root = box.current;
    before.current = null;
    if (!b || !root) return;
    const els = [...root.querySelectorAll<HTMLElement>("[data-flip]")];
    settle(els);
    const top = root.scrollTop - 80;
    const bottom = root.scrollTop + root.clientHeight + 80;
    const near = (a: Picture["at"]) => a.y + a.h > top && a.y < bottom;
    const moves: [HTMLElement, Pose][] = [];
    const comes: [HTMLElement, Pose][] = [];
    const jumps: (Picture | null)[] = [];
    const here = new Set<string>();
    for (const el of els) {
      const k = el.dataset.flip!;
      here.add(k);
      const now = placeIn(el, root);
      const old = b.get(k);
      if (!old) { if (near(now)) comes.push([el, { opacity: 0, y: -4 }]); continue; }
      const dy = old.at.y - now.y;
      if (Math.abs(dy) <= 0.5 || !(near(now) || near(old.at))) continue;
      // A row that changes places with others would slide through their words:
      // it fades where it was and comes in where it goes instead.
      if (Math.abs(dy) > old.at.h * 1.5) {
        if (near(old.at)) jumps.push(picture(el, root, {}, old.at));
        if (near(now)) comes.push([el, { opacity: 0, y: dy > 0 ? 4 : -4 }]);
      } else moves.push([el, { y: dy }]);
    }
    playAll(moves, { dur: "--m-move", ease: "--ease-move" });
    // What comes waits until the rows around it have mostly made room.
    playAll(comes, moves.length ? { dur: "--m-enter", after: "--m-move", afterShare: 0.5 } : { dur: "--m-enter" });
    const gone = [...b].filter(([k, v]) => !here.has(k) && near(v.at)).slice(0, GONE_DRAWN);
    for (const [, v] of gone) letGo(picture(v.node, root, {}, v.at), root, { opacity: 0, scale: 0.98 });
    for (const j of jumps) letGo(j, root, { opacity: 0 });
  });
}

/**
 * The open job's ground: one surface under the rows that glides to the
 * open row, so choosing another job moves it rather than blinking. The row
 * itself drops its own ground while this one stands under it.
 */
export function useSelection(box: RefObject<HTMLElement | null>, openId: string | null): void {
  const last = useRef<{ x: number; y: number; w: number; h: number } | null>(null);
  const place = useRef<(glide: boolean) => void>(() => {});
  place.current = (glide) => {
    const root = box.current;
    const sel = root?.querySelector<HTMLElement>(":scope > .sel");
    if (!root || !sel) return;
    const row = openId ? root.querySelector<HTMLElement>(`.row.open[data-row="${CSS.escape(openId)}"]`) : null;
    if (!row) {
      if (last.current) { last.current = null; sel.style.opacity = "0"; root.removeAttribute("data-glide"); }
      return;
    }
    const to = { x: row.offsetLeft, y: row.offsetTop, w: row.offsetWidth, h: row.offsetHeight };
    const was = last.current;
    if (was && was.x === to.x && was.y === to.y && was.w === to.w && was.h === to.h) return;
    // Where the ground is drawn now, mid-glide included.
    const from = was && glide && sel.style.opacity !== "0" ? placeIn(sel, root) : null;
    last.current = to;
    const s = sel.style;
    s.left = `${to.x}px`;
    s.top = `${to.y}px`;
    s.width = `${to.w}px`;
    s.height = `${to.h}px`;
    root.setAttribute("data-glide", "");
    if (from && to.h > 0) {
      play(sel, { x: from.x - to.x, y: from.y - to.y, sy: from.h / to.h }, { dur: "--m-move", ease: "--ease-move" });
    } else if (glide && s.opacity === "0") {
      play(sel, { opacity: 0 }, { dur: "--m-enter" });
    } else {
      settle([sel]);
    }
  };

  useLayoutEffect(() => { place.current(true); });

  // A change of width or text size moves the rows with no new render: follow at once.
  useLayoutEffect(() => {
    const root = box.current;
    if (!root || typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(() => place.current(false));
    ro.observe(root);
    const content = root.querySelector(".row");
    if (content) ro.observe(content);
    return () => ro.disconnect();
  }, [box]);
}
