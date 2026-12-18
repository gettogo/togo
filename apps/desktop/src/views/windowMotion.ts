import { useLayoutEffect, useRef, type RefObject } from "react";
import { letGo, ms, picture, placeIn, play, playAll, response, settle, slowTokens, type Picture } from "./motion";
import type { Layout } from "./props";
import { Spring } from "./spring";

// The window's larger motions: the list folding away and back, another job
// coming onto the sheet, and the work pane opening and closing.

/**
 * The list folds away under the sheet and comes back from under it. One
 * grid track follows a spring: the list keeps its own width, so its words
 * never wrap again, and the sheet glides over it. A list on its way out is
 * a still copy, so the page underneath is already the one without it.
 */
export function useSideMotion(win: RefObject<HTMLElement | null>, layout: Layout): void {
  const seen = useRef(layout);
  const leaving = useRef<Picture | null>(null);
  const crumbAt = useRef<number | null>(null);
  if (layout !== seen.current) {
    const w = win.current;
    leaving.current = layout === "focus" && w ? picture(w.querySelector(":scope > .list"), w, { dur: "--m-side" }) : null;
    crumbAt.current = crumbX(w);
    seen.current = layout;
  }

  const spring = useRef<Spring | null>(null);
  const width = useRef(0);
  const ghost = useRef<HTMLElement | null>(null);
  const first = useRef(true);
  const crumb = useRef<{ el: HTMLElement; dx: number; from: number; to: number } | null>(null);

  useLayoutEffect(() => {
    if (first.current) { first.current = false; return; }
    const w = win.current;
    if (!w || !ms("--m-side")) return;
    const sheet = w.querySelector<HTMLElement>(":scope > .sheet");
    const list = () => w.querySelector<HTMLElement>(":scope > .list:not(.ghost)") ?? ghost.current;

    // The crumb in the head moves over by the room the list button takes or
    // gives, on the same spring, so it never runs ahead of the sheet.
    const c = w.querySelector<HTMLElement>(".head .crumb");
    if (c) settle([c]);
    const now = crumbX(w);
    crumb.current = c && crumbAt.current !== null && now !== null && Math.abs(crumbAt.current - now) > 0.5 ? { el: c, dx: crumbAt.current - now, from: 0, to: 0 } : null;

    const pic = leaving.current;
    leaving.current = null;
    if (layout === "focus") {
      if (pic) {
        ghost.current?.remove();
        const n = pic.node;
        n.setAttribute("aria-hidden", "true");
        n.inert = true;
        n.classList.add("ghost");
        Object.assign(n.style, { position: "absolute", left: "0", top: "0", height: "100%", width: `${pic.at.w}px`, pointerEvents: "none" });
        w.prepend(n);
        const all = [n, ...n.querySelectorAll<HTMLElement>("*")];
        for (const [i, top] of pic.scrolls) { const el = all[i]; if (el) el.scrollTop = top; }
        ghost.current = n;
        if (!spring.current || spring.current.resting) width.current = pic.at.w;
      }
    } else {
      ghost.current?.remove();
      ghost.current = null;
      width.current = list()?.offsetWidth ?? width.current;
    }
    const W = width.current;
    if (!W) return;

    const apply = (x: number) => {
      const f = Math.max(0, Math.min(1, x / W));
      w.style.gridTemplateColumns = `${x.toFixed(2)}px minmax(0, 1fr)`;
      if (sheet) sheet.style.marginLeft = `calc(var(--gap) * ${(1 - f).toFixed(4)})`;
      const l = list();
      if (l) { l.style.transform = `translateX(${(-(1 - f) * 24).toFixed(2)}px)`; l.style.opacity = f.toFixed(3); }
      const k = crumb.current;
      if (k) {
        const left = k.from === k.to ? 0 : Math.max(0, Math.min(1, (x - k.to) / (k.from - k.to)));
        k.el.style.transform = left > 0.001 ? `translateX(${(k.dx * left).toFixed(2)}px)` : "";
      }
    };
    const done = () => {
      w.style.gridTemplateColumns = "";
      if (sheet) sheet.style.marginLeft = "";
      const l = w.querySelector<HTMLElement>(":scope > .list:not(.ghost)");
      if (l) { l.style.transform = ""; l.style.opacity = ""; }
      ghost.current?.remove();
      ghost.current = null;
      if (crumb.current) crumb.current.el.style.transform = "";
      crumb.current = null;
    };
    const resp = response("--m-side");
    if (!spring.current || spring.current.resting) spring.current = new Spring(layout === "focus" ? W : 0, apply, resp, done);
    const s = spring.current;
    s.x = Math.max(0, Math.min(W, s.x));
    if (crumb.current) { crumb.current.from = s.x; crumb.current.to = layout === "focus" ? 0 : W; }
    apply(s.x);
    s.to(layout === "focus" ? 0 : W, resp);
  }, [layout, win]);

  useLayoutEffect(() => {
    slowTokens();
    return () => { spring.current?.stop(); ghost.current?.remove(); };
  }, []);
}

/** The crumb's place in the head as drawn now, from the sheet's left edge. */
function crumbX(w: HTMLElement | null): number | null {
  const c = w?.querySelector(".head .crumb");
  const sheet = w?.querySelector(":scope > .sheet");
  return c && sheet ? c.getBoundingClientRect().left - sheet.getBoundingClientRect().left : null;
}

/**
 * Another job on the sheet: the new one fades up a few pixels while the
 * old one is already gone, so the two never stand over each other.
 */
export function useSwitchMotion(win: RefObject<HTMLElement | null>, id: string | null): void {
  const last = useRef(id);
  useLayoutEffect(() => {
    const was = last.current;
    last.current = id;
    const w = win.current;
    if (!w || was === null || id === null || was === id) return;
    const els = [w.querySelector<HTMLElement>(".sheet > .body"), w.querySelector<HTMLElement>(".head .crumb"), w.querySelector<HTMLElement>(".head .who")];
    playAll(els.filter((e): e is HTMLElement => !!e).map((e, i) => [e, i ? { opacity: 0 } : { opacity: 0, y: 4 }]), { dur: "--m-switch" });
  }, [id, win]);
}

/**
 * The work pane opening and closing on the same job: the conversation
 * glides to its new middle while the pane fades in from a few pixels to
 * the right, or a copy of it fades out there.
 */
export function usePaneMotion(body: RefObject<HTMLElement | null>, paned: boolean, id: string | null): void {
  const seen = useRef({ paned, id });
  const before = useRef<{ left: number; pane: Picture | null } | null>(null);
  if (paned !== seen.current.paned || id !== seen.current.id) {
    const b = body.current;
    const col = b?.querySelector<HTMLElement>(":scope > .talk .talk-in > div");
    // Another job is a switch, which has a motion of its own.
    before.current = b && col && id === seen.current.id && ms("--m-move")
      ? { left: placeIn(col, b).x, pane: paned ? null : picture(b.querySelector(":scope > .work"), b) }
      : null;
    seen.current = { paned, id };
  }
  useLayoutEffect(() => {
    const b = body.current;
    const was = before.current;
    before.current = null;
    if (!b || !was) return;
    // The text column keeps its left edge where it was and glides from there:
    // its width has changed, so lining up the middles would push it off the sheet.
    const talk = b.querySelector<HTMLElement>(":scope > .talk");
    const col = talk?.querySelector<HTMLElement>(".talk-in > div");
    if (talk && col) {
      settle([talk]);
      const dx = was.left - placeIn(col, b).x;
      if (Math.abs(dx) > 0.5) play(talk, { x: dx }, { dur: "--m-move", ease: "--ease-move" });
    }
    if (paned) play(b.querySelector<HTMLElement>(":scope > .work"), { x: 16, opacity: 0 }, { dur: "--m-move", ease: "--ease-move", fade: "--m-exit" });
    else letGo(was.pane, b, { x: 16, opacity: 0 }, {}, 2);
  }, [paned, id, body]);
}
