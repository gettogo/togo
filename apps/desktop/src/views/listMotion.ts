import { useLayoutEffect, useRef, type RefObject } from "react";
import { letGo, ms, picture, placeIn, play, playAll, response, settle, type Picture, type Pose } from "./motion";
import { Spring } from "./spring";

// The list's motion: rows pushed along glide to their new place, rows that
// come or change places fade in, rows that go fade out where they stood.

type Seen = Map<string, { at: Picture["at"]; node: HTMLElement; was: Picture | null }>;

/** At most this many leaving rows are drawn fading; more would only cost frames. */
const GONE_DRAWN = 12;

// Rows in or near sight are also copied as they look now, so one that
// changes places can fade out where it was with its old words.
function snap(root: HTMLElement): Seen {
  const out: Seen = new Map();
  const top = root.scrollTop - 80;
  const bottom = root.scrollTop + root.clientHeight + 80;
  for (const el of root.querySelectorAll<HTMLElement>("[data-flip]")) {
    const at = placeIn(el, root);
    out.set(el.dataset.flip!, { at, node: el, was: at.y + at.h > top && at.y < bottom ? picture(el, root, {}, at) : null });
  }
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
      if (!old) { if (near(now)) comes.push([el, { opacity: 0 }]); continue; }
      const dy = old.at.y - now.y;
      if (Math.abs(dy) <= 0.5 || !(near(now) || near(old.at))) continue;
      // A row that changes places with others would slide through their words:
      // it fades where it was and comes in where it goes instead.
      if (Math.abs(dy) > old.at.h * 1.5) {
        if (near(old.at)) jumps.push(old.was);
        if (near(now)) comes.push([el, { opacity: 0 }]);
      } else moves.push([el, { y: dy }]);
    }
    playAll(moves, { dur: "--m-move", ease: "--ease-move" });
    // What comes waits until the rows around it have mostly made room.
    playAll(comes, moves.length ? { dur: "--m-enter", after: "--m-move", afterShare: 0.5 } : { dur: "--m-enter" });
    const gone = [...b].filter(([k, v]) => !here.has(k) && near(v.at)).slice(0, GONE_DRAWN);
    for (const [, v] of gone) letGo(v.was, root, { opacity: 0, scale: 0.98 });
    for (const j of jumps) letGo(j, root, { opacity: 0 });
  });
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
  if (was && was.lead !== lead && row.current) line.current = picture(row.current.querySelector(".row-t b"), row.current);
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
    const late = needs && !prev.needs ? ({ after: "--m-move", afterShare: 1 } as const) : {};
    if (pic && prev.lead !== lead) {
      letGo(pic, el, { y: -8, opacity: 0 }, { dur: "--m-enter", ...late });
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
