import { useLayoutEffect, useRef, type RefObject } from "react";
import { letGo, ms, picture, placeIn, play, playAll, response, settle, type Picture, type Pose } from "./motion";
import { Spring } from "./spring";

// The list's motion: rows glide to their new place, a job keeps its own
// row through any change, and the find field opens out of its tool.

type Seen = Map<string, Picture["at"]>;


function snap(root: HTMLElement): Seen {
  const out: Seen = new Map();
  for (const el of root.querySelectorAll<HTMLElement>("[data-flip]")) out.set(el.dataset.flip!, placeIn(el, root));
  return out;
}

/**
 * Moves the list's rows and headings from where they were drawn to where
 * the new order puts them. A row that changes places with others travels
 * over them on its own ground, so its words never run through theirs.
 * `key` changes whenever the order or the rows do.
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
    for (const el of els) {
      const old = b.get(el.dataset.flip!);
      if (!old) continue;
      const now = placeIn(el, root);
      const dy = old.y - now.y;
      if (Math.abs(dy) <= 0.5 || !(near(now) || near(old))) continue;
      moves.push([el, { y: dy }]);
      if (Math.abs(dy) > old.h * 1.5 && !el.classList.contains("open")) travel(el);
    }
    playAll(moves, { dur: "--m-move", ease: "--ease-move" });
  });
}

const travelling = new WeakMap<HTMLElement, ReturnType<typeof setTimeout>>();
function travel(el: HTMLElement): void {
  el.classList.add("travel");
  clearTimeout(travelling.get(el));
  travelling.set(el, setTimeout(() => el.classList.remove("travel"), ms("--m-move") + 40));
}

/**
 * A row's own life: when what it leads with changes (a job that starts to
 * need you leads with its question), the old line rolls up out of the row
 * as the new one rolls in under it; the project mark answers once when a
 * question comes, and gives a smaller nod when a working job records a
 * new step. Each is one event, never a loop.
 */
export function useRowLife(row: RefObject<HTMLElement | null>, lead: string, needs: boolean, worked: string | null): void {
  const last = useRef<{ lead: string; needs: boolean; worked: string | null } | null>(null);
  const line = useRef<Picture | null>(null);
  const was = last.current;
  const words = row.current?.querySelector(".row-t");
  if (was && was.lead !== lead && words) line.current = picture(words.querySelector("b"), words);
  const mark = useRef<Spring | null>(null);

  useLayoutEffect(() => {
    const prev = last.current;
    last.current = { lead, needs, worked };
    const el = row.current;
    const pic = line.current;
    line.current = null;
    if (!prev || !el || !ms("--m-move")) return;
    // A job that starts to need you also moves up among the rows: it comes
    // into its place with its old words, then hands them over.
    const late = (needs && !prev.needs) || el.classList.contains("travel") ? ({ after: "--m-move", afterShare: 1 } as const) : {};
    if (pic && prev.lead !== lead) {
      letGo(pic, el.querySelector(".row-t"), { y: -8, opacity: 0 }, { dur: "--m-enter", ...late });
      play(el.querySelector<HTMLElement>(".row-t b"), { y: 10, opacity: 0 }, { dur: "--m-enter", ...late });
    }
    // Percent above its size, as a kick the spring brings back.
    const kick = needs && (!prev.needs || prev.lead !== lead) ? 520 : worked !== prev.worked && worked !== null && prev.worked !== null ? 260 : 0;
    const svg = el.querySelector<SVGElement>(".pmark");
    if (!kick || !svg) return;
    if (!mark.current) mark.current = new Spring(0, (x) => { svg.style.transform = Math.abs(x) > 0.05 ? `scale(${(1 + x / 100).toFixed(4)})` : ""; }, response("--m-nudge"));
    const s = mark.current;
    const go = () => { s.v += kick; s.to(0, response("--m-nudge")); };
    if ("after" in late) setTimeout(go, ms("--m-move"));
    else go();
  });
  useLayoutEffect(() => () => mark.current?.stop(), []);
}

/**
 * The find field belongs to the search tool: it opens out of that button
 * as the rows move down to make room, in one move, and closes back into it.
 */
export function useFindMotion(rows: RefObject<HTMLDivElement | null>, shown: boolean): void {
  const seen = useRef(shown);
  const before = useRef<{ top: number; field: Picture | null } | null>(null);
  if (shown !== seen.current) {
    const r = rows.current;
    const nav = r?.parentElement;
    before.current = r && nav ? { top: placeIn(r, nav).y, field: shown ? null : picture(nav.querySelector(".find:not(.ghost)"), nav, { dur: "--m-move" }) } : null;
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
    const tool = nav.querySelector(".bar .tool[aria-keyshortcuts='Meta+F']");
    // A closing copy sits before the live field. It is removed below,
    // so it would have no easing token by the time animate reads it.
    const field = shown ? nav.querySelector<HTMLElement>(".find:not(.ghost)") : null;
    if (!tool) return;
    // Carry the search icon from the tool to its place in the field.
    // The field unrolls behind it. Clipping keeps the letters at full size.
    const token = placeIn(tool, nav);
    const box = field ? placeIn(field, nav) : b.field?.at;
    const el = field ?? b.field?.node;
    const duration = ms("--m-move");
    if (!box || !el || !duration) return;
    const offset = { x: token.x - box.x, y: token.y - box.y };
    if (field) {
      nav.querySelectorAll(":scope > .find.ghost").forEach((g) => g.remove());
      play(field, offset, { dur: "--m-move" });
    } else if (b.field) {
      letGo(b.field, nav, { ...offset, opacity: 0 }, { dur: "--m-move" }, 1);
    }
    const closed = `inset(0 ${Math.max(0, box.w - token.w)}px 0 0 round var(--r3))`;
    const open = "inset(0 0px 0 0 round var(--r3))";
    el.animate?.({ clipPath: field ? [closed, open] : [open, closed] }, {
      duration, easing: getComputedStyle(el).getPropertyValue("--ease-out").trim(), fill: "backwards",
    });
  }, [shown, rows]);
}

/**
 * A section's count turns over when a job comes into it or leaves it: the
 * old number moves out of its slot as the new one moves in, upward when
 * the count grows and downward when it shrinks, in step with the rows.
 */
export function useCount(slot: RefObject<HTMLElement | null>, n: number, turn = true): void {
  const last = useRef(n);
  const old = useRef<Picture | null>(null);
  if (turn && n !== last.current && slot.current) old.current = picture(slot.current.firstElementChild, slot.current, { dur: "--m-move" });
  useLayoutEffect(() => {
    const was = last.current;
    last.current = n;
    const el = slot.current;
    const pic = old.current;
    old.current = null;
    if (!turn || !el || was === n || !pic) return;
    const h = el.offsetHeight;
    const dir = n > was ? 1 : -1;
    letGo(pic, el, { y: -dir * h, opacity: 1 }, { dur: "--m-move", ease: "--ease-move" });
    play(el.firstElementChild as HTMLElement, { y: dir * h }, { dur: "--m-move", ease: "--ease-move" });
  }, [slot, n, turn]);
}
