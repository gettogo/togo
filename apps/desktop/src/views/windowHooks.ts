import { createElement, useCallback, useEffect, useRef, useState, type ReactNode } from "react";

export function useMedia(query: string): boolean {
  const get = () => typeof matchMedia !== "undefined" && matchMedia(query).matches;
  const [on, setOn] = useState(get);
  useEffect(() => {
    if (typeof matchMedia === "undefined") return;
    const m = matchMedia(query);
    const f = () => setOn(m.matches);
    f();
    m.addEventListener("change", f);
    return () => m.removeEventListener("change", f);
  }, [query]);
  return on;
}

/** A polite live region: says what changed without taking focus from the reader. */
export function useAnnouncer(): { announce: (text: string) => void; region: ReactNode } {
  const [text, setText] = useState("");
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const announce = useCallback((t: string) => {
    // Clear first so the same words spoken twice are still announced.
    setText("");
    if (timer.current) clearTimeout(timer.current);
    timer.current = setTimeout(() => setText(t), 60);
  }, []);
  useEffect(() => () => { if (timer.current) clearTimeout(timer.current); }, []);
  const region = createElement("div", { className: "sr", role: "status", "aria-live": "polite" }, text);
  return { announce, region };
}

const SIZES = [0.875, 1, 1.125, 1.25, 1.5];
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
  /** Returns true when it handled Escape. */
  readonly escape: () => boolean;
}

const REGIONS = [".idx .find", ".apage .scroll", ".dock textarea", "#facing"];

/**
 * Window-wide keys. F6 moves between the index, the page, the dock and the facing page.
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
