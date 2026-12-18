// Small motions shared by the views. Each one moves only transform or
// opacity, starts from what is on screen at that moment, so a second change
// turns it around without a jump, and takes its timing from the tokens in
// tokens.css. With no timing (reduced motion, or no style sheet in tests)
// nothing moves and nothing is left behind.

import { SLOW } from "./spring";

export interface Pose {
  readonly x?: number;
  readonly y?: number;
  readonly scale?: number;
  /** Vertical scale, from the top edge. */
  readonly sy?: number;
  /** Horizontal scale; with it the element keeps the origin it was given. */
  readonly sx?: number;
  readonly opacity?: number;
}

export interface Timing {
  /** Token for the duration, such as "--m-enter". */
  readonly dur?: string;
  /** Token for the curve, such as "--ease-out". */
  readonly ease?: string;
  /** Token for the fade's duration when it differs from the move's. */
  readonly fade?: string;
  /** Token for a wait before it starts, such as "--m-move" to let others make room first. */
  readonly after?: string;
  /** The share of `after` to wait. */
  readonly afterShare?: number;
}

const TOKENS = ["--m-press", "--m-hover", "--m-hover-in", "--m-exit", "--m-enter", "--m-switch", "--m-move", "--m-side", "--m-join", "--m-hover-follow", "--m-nudge"];

/** A duration token as a spring's response in seconds; springs slow themselves. */
export const response = (name: string): number => ms(name) / SLOW / 1000;
let slowed = false;

// ?slow=4 slows the style sheet's motions as well as the springs.
export function slowTokens(): void {
  if (slowed || SLOW === 1 || typeof document === "undefined") return;
  slowed = true;
  const root = document.documentElement;
  for (const t of TOKENS) {
    const v = readMs(t);
    if (v) root.style.setProperty(t, `${v * SLOW}ms`);
  }
}

function readMs(name: string): number {
  if (typeof document === "undefined" || typeof getComputedStyle === "undefined") return 0;
  const v = getComputedStyle(document.documentElement).getPropertyValue(name).trim();
  if (!v) return 0;
  const n = parseFloat(v);
  if (!Number.isFinite(n)) return 0;
  return v.endsWith("ms") ? n : v.endsWith("s") ? n * 1000 : n;
}

/** A duration token in milliseconds; 0 when nothing should move. */
export function ms(name: string): number {
  slowTokens();
  return readMs(name);
}

const curve = (name: string) => `var(${name})`;

export function transformOf(p: Pose): string {
  const parts: string[] = [];
  if (p.x || p.y) parts.push(`translate(${p.x ?? 0}px, ${p.y ?? 0}px)`);
  if (p.scale !== undefined && p.scale !== 1) parts.push(`scale(${p.scale})`);
  if (p.sx !== undefined) parts.push(`scale(${p.sx}, ${p.sy ?? 1})`);
  else if (p.sy !== undefined && p.sy !== 1) parts.push(`scaleY(${p.sy})`);
  return parts.join(" ");
}

const runs = new WeakMap<HTMLElement, number>();

/**
 * Draws each element at its pose at once, then lets all of them move to
 * where their layout puts them. One style flush for the whole batch.
 */
export function playAll(list: readonly (readonly [HTMLElement, Pose])[], t: Timing = {}): void {
  const d = ms(t.dur ?? "--m-enter");
  const f = ms(t.fade ?? t.dur ?? "--m-enter");
  if (!d || !list.length) return;
  const ease = curve(t.ease ?? "--ease-out");
  const wait = t.after ? Math.round(ms(t.after) * (t.afterShare ?? 1)) : 0;
  for (const [el, from] of list) {
    el.style.transition = "none";
    el.style.transform = transformOf(from);
    if (from.sy !== undefined && from.sx === undefined) el.style.transformOrigin = "top";
    if (from.opacity !== undefined) el.style.opacity = String(from.opacity);
  }
  void list[0]![0].offsetWidth;
  for (const [el] of list) {
    const id = (runs.get(el) ?? 0) + 1;
    runs.set(el, id);
    el.style.transition = `transform ${d}ms ${ease} ${wait}ms, opacity ${f}ms var(--ease-out) ${wait}ms`;
    el.style.transform = "";
    el.style.opacity = "";
    setTimeout(() => {
      if (runs.get(el) !== id) return;
      el.style.transition = "";
      el.style.transformOrigin = "";
    }, wait + Math.max(d, f) + 40);
  }
}

export const play = (el: HTMLElement | null | undefined, from: Pose, t: Timing = {}): void => {
  if (el) playAll([[el, from]], t);
};

/** Where an element is drawn now, transform included, relative to a box. */
export function placeIn(el: Element, box: Element): { x: number; y: number; w: number; h: number } {
  const r = el.getBoundingClientRect();
  const b = box.getBoundingClientRect();
  return { x: r.left - b.left + box.scrollLeft, y: r.top - b.top + box.scrollTop, w: r.width, h: r.height };
}

/** Takes off any motion still running, so the layout's own place can be measured. */
export function settle(els: Iterable<HTMLElement>): void {
  for (const el of els) {
    runs.set(el, (runs.get(el) ?? 0) + 1);
    el.style.transition = "none";
    el.style.transform = "";
    el.style.opacity = "";
    el.style.transformOrigin = "";
  }
}

// What a copy must not keep: anything found by ID, key, focus or the question's guard.
const MARKS = ["id", "data-row", "data-flip", "data-anchor", "data-works", "data-step", "data-file-step", "data-linked", "data-request", "data-choice", "aria-controls", "aria-labelledby", "aria-describedby"];

export interface Picture {
  readonly node: HTMLElement;
  readonly at: { x: number; y: number; w: number; h: number };
  /** Scrolled parts of the copy: their index in it and how far they were scrolled. */
  readonly scrolls: readonly (readonly [number, number])[];
}

/**
 * A still copy of an element about to leave, taken while it is on screen.
 * Null when nothing should move.
 */
export function picture(el: Element | null | undefined, box: Element | null | undefined, t: Timing = {}, at?: Picture["at"]): Picture | null {
  if (!(el instanceof HTMLElement) || !box || !ms(t.dur ?? "--m-exit")) return null;
  const node = el.cloneNode(true) as HTMLElement;
  // Inline styles are copied through the style object, which the page's policy allows.
  const from = [el, ...el.querySelectorAll<HTMLElement>("*")];
  const to = [node, ...node.querySelectorAll<HTMLElement>("*")];
  const scrolls: [number, number][] = [];
  to.forEach((c, i) => {
    const o = from[i]!;
    c.removeAttribute("style");
    if (o.style?.cssText) c.style.cssText = o.style.cssText;
    for (const m of MARKS) c.removeAttribute(m);
    if (o.scrollTop) scrolls.push([i, o.scrollTop]);
  });
  node.querySelectorAll(".plate").forEach((p) => p.remove());
  return { node, at: at ?? placeIn(el, box), scrolls };
}

/**
 * Lays a copy where its element was and lets it go to a pose, then drops
 * it. It takes no pointer, no focus and nothing from a screen reader.
 */
export function letGo(p: Picture | null, box: Element | null | undefined, to: Pose, t: Timing = {}, z = 0): void {
  if (!p || !(box instanceof HTMLElement)) return;
  const d = ms(t.dur ?? "--m-exit");
  if (!d) return;
  const n = p.node;
  n.setAttribute("aria-hidden", "true");
  n.inert = true;
  n.classList.add("ghost");
  const s = n.style;
  s.position = "absolute";
  s.left = `${p.at.x}px`;
  s.top = `${p.at.y}px`;
  s.width = `${p.at.w}px`;
  s.height = `${p.at.h}px`;
  s.margin = "0";
  s.pointerEvents = "none";
  s.zIndex = String(z);
  // Inline, so a style sheet's starting style for what comes never applies to a copy that goes.
  s.transition = "none";
  s.opacity = "1";
  box.prepend(n);
  const all = [n, ...n.querySelectorAll<HTMLElement>("*")];
  for (const [i, top] of p.scrolls) { const el = all[i]; if (el) el.scrollTop = top; }
  void n.offsetWidth;
  const wait = t.after ? Math.round(ms(t.after) * (t.afterShare ?? 1)) : 0;
  s.transition = `transform ${d}ms ${curve(t.ease ?? "--ease-out")} ${wait}ms, opacity ${d}ms var(--ease-out) ${wait}ms`;
  s.transform = transformOf(to);
  s.opacity = String(to.opacity ?? 0);
  setTimeout(() => n.remove(), wait + d + 40);
}
