import { useLayoutEffect, useRef, useState, type RefObject } from "react";
import { ms, response } from "./motion";
import { Spring } from "./spring";

// Rows that belong to a line above them, such as the steps of a group, come
// out from under that line when it opens and go back under it when it
// closes. The space they take grows and shrinks with them, so what follows
// moves along instead of jumping. One spring, turned around from wherever
// it is.

export function useUnfold<T extends HTMLElement>(open: boolean): { shown: boolean; ref: RefObject<T | null> } {
  const ref = useRef<T | null>(null);
  const [closing, setClosing] = useState(false);
  const last = useRef(open);
  const spring = useRef<Spring | null>(null);
  const full = useRef(0);
  if (!open && last.current && !closing && ms("--m-move")) setClosing(true);

  useLayoutEffect(() => {
    const was = last.current;
    last.current = open;
    const el = ref.current;
    if (was === open || !el) return;
    const kids = () => [...el.children] as HTMLElement[];
    const clear = () => {
      el.style.height = "";
      el.style.overflow = "";
      for (const k of kids()) k.style.transform = "";
    };
    if (!ms("--m-move")) { spring.current?.stop(); clear(); setClosing(false); return; }
    const now = spring.current && !spring.current.resting ? spring.current.x : open ? 0 : el.offsetHeight;
    if (open) { clear(); full.current = el.offsetHeight; }
    const apply = (x: number) => {
      el.style.height = `${Math.max(0, x)}px`;
      el.style.overflow = "hidden";
      for (const k of kids()) k.style.transform = `translateY(${(x - full.current).toFixed(2)}px)`;
    };
    const done = () => { clear(); if (!last.current) setClosing(false); };
    spring.current?.stop();
    const s = new Spring(now, apply, response("--m-move"), done);
    if (spring.current) s.v = spring.current.v;
    spring.current = s;
    apply(now);
    s.to(open ? full.current : 0);
  }, [open]);
  useLayoutEffect(() => () => spring.current?.stop(), []);

  return { shown: open || closing, ref };
}
