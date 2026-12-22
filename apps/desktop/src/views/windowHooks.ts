import { createElement, useCallback, useEffect, useRef, useState, type ReactNode, type RefObject } from "react";

/** A polite live region: says what changed without taking focus from the reader. */
export function useAnnouncer(): { announce: (text: string | null) => void; region: ReactNode } {
  const [text, setText] = useState("");
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const announce = useCallback((t: string | null) => {
    // Clear first so the same words spoken twice are still announced.
    setText("");
    if (timer.current !== null) clearTimeout(timer.current);
    timer.current = t === null ? null : setTimeout(() => setText(t), 60);
  }, []);
  useEffect(() => () => { if (timer.current !== null) clearTimeout(timer.current); }, []);
  const region = createElement("div", { id: "announcer", className: "sr", role: "status", "aria-live": "polite" }, text);
  return { announce, region };
}

const SIZES = [0.875, 1, 1.125, 1.25, 1.5, 1.75, 2];
const SIZE_KEY = "togo.textSize";

/** Larger text with Command or Control and plus, minus or zero; every size is in rem. */
export function useTextSize(): void {
  useEffect(() => {
    const root = document.documentElement;
    let i = Number(localStorage.getItem(SIZE_KEY) ?? 1);
    if (!(i >= 0 && i < SIZES.length)) i = 1;
    const apply = () => {
      root.style.fontSize = `${SIZES[i]! * 100}%`;
      localStorage.setItem(SIZE_KEY, String(i));
    };
    apply();
    const onKey = (e: KeyboardEvent) => {
      if (!(e.metaKey || e.ctrlKey) || e.altKey) return;
      if (e.key === "=" || e.key === "+") i = Math.min(SIZES.length - 1, i + 1);
      else if (e.key === "-") i = Math.max(0, i - 1);
      else if (e.key === "0") i = 1;
      else return;
      e.preventDefault();
      apply();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);
}

export interface WindowKeys {
  readonly toggleLayout: () => void;
  readonly layout: (layout: "split" | "focus") => void;
  readonly find: () => void;
  /** Goes to the question; returns true when there was one. */
  readonly question: () => boolean;
  /** Returns true when it handled Escape. */
  readonly escape: () => boolean;
}

const REGIONS = [".list [data-row][tabindex='0']", ".talk-in", ".compose textarea", ".work-scroll"];

/**
 * Window-wide keys. F6 moves between the list, the conversation, the draft and the work pane;
 * Command-J goes to the question.
 * The app's menu sends Find, Split and Focus as togo:find, togo:split and togo:focus,
 * because its shortcuts reach the menu before the page.
 */
export function useWindowKeys(keys: WindowKeys): void {
  const ref = useRef(keys);
  ref.current = keys;
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const mod = e.metaKey || e.ctrlKey;
      if (mod && e.key === "\\") {
        e.preventDefault();
        ref.current.toggleLayout();
      } else if (mod && !e.altKey && !e.shiftKey && e.key.toLowerCase() === "j") {
        if (ref.current.question()) e.preventDefault();
      } else if (mod && e.key.toLowerCase() === "f" && !e.shiftKey) {
        e.preventDefault();
        ref.current.find();
      } else if (e.key === "Escape") {
        if (ref.current.escape()) e.preventDefault();
      } else if (e.key === "F6") {
        const els = REGIONS.map((s) => document.querySelector<HTMLElement>(s)).filter((x): x is HTMLElement => !!x);
        if (!els.length) return;
        e.preventDefault();
        const at = els.findIndex((el) => el.contains(document.activeElement));
        const next = els[(at + (e.shiftKey ? els.length - 1 : 1)) % els.length]!;
        next.focus();
      }
    };
    const menu: [string, () => void][] = [
      ["togo:find", () => ref.current.find()],
      ["togo:split", () => ref.current.layout("split")],
      ["togo:focus", () => ref.current.layout("focus")],
    ];
    window.addEventListener("keydown", onKey);
    for (const [name, f] of menu) window.addEventListener(name, f);
    return () => {
      window.removeEventListener("keydown", onKey);
      for (const [name, f] of menu) window.removeEventListener(name, f);
    };
  }, []);
}

/** The time now, moved on every half minute, for "4m" and "6 min ago". */
export function useNow(every = 30_000): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const t = setInterval(() => setNow(Date.now()), every);
    return () => clearInterval(t);
  }, [every]);
  return now;
}

/** The conversation and the work pane fit side by side: 300 and 360 pixels at least. */
export const PANE_ROOM = 680;

/** True while the element is wide enough for the work pane beside the conversation. */
export function useRoomy(el: RefObject<HTMLElement | null>): boolean {
  const [roomy, setRoomy] = useState(true);
  useEffect(() => {
    const node = el.current;
    if (!node || typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(([e]) => { if (e) setRoomy(e.contentRect.width >= PANE_ROOM); });
    ro.observe(node);
    return () => ro.disconnect();
  }, [el]);
  return roomy;
}

/** Marks the window as in the background while it is, so it can go quiet like a Mac window. */
export function useActive(): void {
  useEffect(() => {
    const root = document.documentElement;
    const set = (on: boolean) => { root.dataset.active = on ? "1" : "0"; };
    set(document.hasFocus());
    const on = () => set(true);
    const off = () => set(false);
    window.addEventListener("focus", on);
    window.addEventListener("blur", off);
    return () => { window.removeEventListener("focus", on); window.removeEventListener("blur", off); };
  }, []);
}
