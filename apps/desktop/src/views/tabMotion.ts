import { useLayoutEffect, useRef, type RefObject } from "react";
import { ms, play, response } from "./motion";
import { Pill } from "./pill";
import { Spring } from "./spring";

// The open job's tab and the pointer's highlight in the list. Both are one
// surface each, drawn from moving pieces (see pill.ts), so a change of row
// is that surface travelling, never one fill fading while another appears.

/** How far the tab stands out of the sheet while it travels along the seam. */
const SHOULDER = 6;
// The shoulder passes the seam at the spring's fastest point. Give
// even adjacent rows a visible bend there, then allow more of the
// path for longer trips. The spring still runs as one continuous move.
function seamLength(dy: number, width: number): number {
  return Math.min(width * 1.5, width * .65 + Math.abs(dy));
}

interface Shape { y: number; h: number; w: number }
type Seg = { kind: "w"; y: number; h: number; from: number; to: number; len: number } | { kind: "v"; y0: number; h0: number; y1: number; h1: number; len: number };

const radius = (el: Element) => parseFloat(getComputedStyle(el).getPropertyValue("--r2")) || 10;

/** The path from one shape to another: into the sheet, along its edge, out into the row. */
function pathOf(a: Shape, b: { y: number; h: number }, W: number): Seg[] {
  if (Math.abs(a.y - b.y) < 0.5 && Math.abs(a.h - b.h) < 0.5) return [{ kind: "w", y: b.y, h: b.h, from: a.w, to: W, len: Math.abs(W - a.w) }];
  const s = Math.min(SHOULDER, W);
  return [
    { kind: "w", y: a.y, h: a.h, from: a.w, to: s, len: Math.max(0, a.w - s) },
    { kind: "v", y0: a.y, h0: a.h, y1: b.y, h1: b.h, len: seamLength(b.y - a.y, W) },
    { kind: "w", y: b.y, h: b.h, from: s, to: W, len: W - s },
  ];
}

function along(path: Seg[], x: number): { shape: Shape; seg: number } {
  let left = x;
  let last: Shape = { y: 0, h: 0, w: 0 };
  for (let i = 0; i < path.length; i++) {
    const g = path[i]!;
    const f = g.len ? Math.max(0, Math.min(1, left / g.len)) : 1;
    if (g.kind === "w") last = { y: g.y, h: g.h, w: g.from + (g.to - g.from) * f };
    else last = { y: g.y0 + (g.y1 - g.y0) * f, h: g.h0 + (g.h1 - g.h0) * f, w: last.w };
    if (left <= g.len || i === path.length - 1) return { shape: last, seg: i };
    left -= g.len;
  }
  return { shape: last, seg: path.length - 1 };
}

/**
 * The open tab is the sheet's surface run out into its row. Opening another
 * job pulls it into the sheet, carries it along the sheet's edge as a
 * shoulder to the new row's height and draws it out into that row, all on
 * one spring that can be turned around from wherever it is.
 */
export function useTab(box: RefObject<HTMLElement | null>, openId: string | null): void {
  const s = useRef({
    pill: null as Pill | null, cur: null as Shape | null, to: null as { id: string; y: number; h: number; W: number } | null,
    path: [] as Seg[], spring: null as Spring | null, X: 0,
  });

  const sync = (glide: boolean) => {
    const root = box.current;
    const el = root?.querySelector<HTMLElement>(":scope > .sel");
    if (!root || !el) return;
    const t = s.current;
    t.pill ??= new Pill(el, radius(root), 0);
    const row = openId ? root.querySelector<HTMLElement>(`.row.open[data-row="${CSS.escape(openId)}"]`) : null;
    if (!row) {
      t.spring?.stop();
      t.cur = null;
      t.to = null;
      el.style.visibility = "hidden";
      root.removeAttribute("data-tab");
      return;
    }
    const to = { id: openId!, y: row.offsetTop, h: row.offsetHeight, W: row.offsetWidth };
    const was = t.to;
    if (was && was.id === to.id && was.y === to.y && was.h === to.h && was.W === to.W) return;
    t.to = to;
    t.X = row.offsetLeft + row.offsetWidth;
    el.style.visibility = "";
    root.setAttribute("data-tab", "");
    const pill = t.pill;
    const draw = (sh: Shape) => { t.cur = sh; pill.draw({ x: t.X - sh.w, y: sh.y, w: sh.w, h: sh.h }); };
    const moving = t.spring && !t.spring.resting;
    if (!t.cur || !glide || !ms("--m-join")) {
      t.spring?.stop();
      pill.size(to.W, to.h);
      draw({ y: to.y, h: to.h, w: to.W });
      return;
    }
    // The same row moved with the list: the tab rides along with it.
    if (was && was.id === to.id && !moving) {
      const dy = t.cur.y - to.y;
      pill.size(to.W, to.h);
      draw({ y: to.y, h: to.h, w: to.W });
      if (Math.abs(dy) > 0.5) play(el, { y: dy }, { dur: "--m-move", ease: "--ease-move" });
      return;
    }
    // Keep its speed when it is still on its way into the sheet or along it.
    const old = t.spring;
    const keep = old && moving ? (along(t.path, old.x).seg < t.path.length - 1 ? Math.abs(old.v) : 0) : 0;
    old?.stop();
    t.path = pathOf(t.cur, to, to.W);
    const total = t.path.reduce((n, g) => n + g.len, 0);
    pill.size(to.W, Math.max(to.h, t.cur.h));
    const sp = new Spring(0, (x) => draw(along(t.path, x).shape), response("--m-join"));
    sp.v = keep;
    t.spring = sp;
    sp.to(total);
  };

  const run = useRef(sync);
  run.current = sync;
  useLayoutEffect(() => run.current(true));
  useLayoutEffect(() => {
    const root = box.current;
    if (!root || typeof ResizeObserver === "undefined") return;
    // A change of width or text size redraws it where the row now is.
    const ro = new ResizeObserver(() => { const t = s.current; if (!t.spring || t.spring.resting) { t.to = null; run.current(false); } });
    ro.observe(root);
    const first = root.querySelector(".row");
    if (first) ro.observe(first);
    return () => { ro.disconnect(); s.current.spring?.stop(); };
  }, [box]);
}

/**
 * The pointer's highlight: one quiet surface that follows the pointer from
 * row to row, taking each row's own height. It stays off the open tab and
 * gives way to it on a press.
 */
export function useHover(box: RefObject<HTMLElement | null>): void {
  useLayoutEffect(() => {
    const root = box.current;
    const el = root?.querySelector<HTMLElement>(":scope > .hov");
    if (!root || !el) return;
    const pill = new Pill(el, radius(root), radius(root));
    const at = { x: 0, w: 0, y: 0, h: 0 };
    const draw = () => pill.draw({ x: at.x, y: at.y, w: at.w, h: at.h });
    const ys = new Spring(0, (v) => { at.y = v; draw(); }, response("--m-hover-follow"));
    const hs = new Spring(0, (v) => { at.h = v; draw(); }, response("--m-hover-follow"));
    let shown = false;
    let bh = 0;
    const hide = () => { if (shown) { shown = false; el.classList.remove("on"); } };
    const over = (target: EventTarget | null) => {
      const row = target instanceof Element ? target.closest<HTMLElement>(".row") : null;
      if (!row || !root.contains(row) || row.classList.contains("open") || row.classList.contains("ghost")) { hide(); return; }
      const y = row.offsetTop + 1;
      const h = row.offsetHeight - 2;
      if (h > bh || row.offsetWidth !== at.w) { bh = Math.max(bh, h); pill.size(row.offsetWidth, bh); }
      at.x = row.offsetLeft;
      at.w = row.offsetWidth;
      if (!shown || !ms("--m-hover-in")) { ys.set(y); hs.set(h); }
      else { ys.to(y); hs.to(h); }
      if (!shown) { shown = true; el.classList.add("on"); }
    };
    const onMove = (e: PointerEvent) => { if (e.pointerType === "mouse") over(e.target); };
    const onDown = () => hide();
    root.addEventListener("pointermove", onMove);
    root.addEventListener("pointerleave", hide);
    root.addEventListener("pointerdown", onDown);
    root.addEventListener("scroll", hide, { passive: true });
    return () => {
      ys.stop(); hs.stop();
      root.removeEventListener("pointermove", onMove);
      root.removeEventListener("pointerleave", hide);
      root.removeEventListener("pointerdown", onDown);
      root.removeEventListener("scroll", hide);
    };
  }, [box]);
}
