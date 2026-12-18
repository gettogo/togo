import { useLayoutEffect, useRef, type CSSProperties, type RefObject } from "react";
import type { ConversationHead, ProjectMark } from "./props";
import { markLook } from "./marks";
import { ms } from "./motion";

export function projectInk(mark: ProjectMark | null | undefined) {
  const tint = markLook(mark).colour;
  return tint ? { "--trace-dark": tint.dark, "--trace-light": tint.light } as CSSProperties : undefined;
}

// The pieces that separate under a press meet in the title of the new
// project. Keep the imprint still when another job shares the project.
export function useImprint(body: RefObject<HTMLElement | null>, head: ConversationHead | undefined) {
  const project = head && JSON.stringify([head.projectName, head.projectMark?.mark, head.projectMark?.tint]);
  const previous = useRef(project);
  useLayoutEffect(() => {
    const from = previous.current;
    previous.current = project;
    const svg = body.current?.parentElement?.querySelector(".crumb .pmark");
    const duration = ms("--m-nudge");
    if (!svg?.animate || !project || !from || from === project || !duration) return;
    const ease = getComputedStyle(svg).getPropertyValue("--ease-out").trim();
    const parts = [...svg.querySelectorAll("path")].map((part) => {
      const pose = getComputedStyle(part).getPropertyValue("--set").trim() || "none";
      return part.animate([{ transform: pose }, { transform: "none" }], { duration, easing: ease });
    });
    return () => parts.forEach((a) => a.cancel());
  }, [body, project]);
}

// Cross-reference the exact work ID, never a filename that might occur in
// several steps. A folded group stands for its children until expanded.
export function useFileTrace(body: RefObject<HTMLElement | null>, job: string | null, page: string | null) {
  useLayoutEffect(() => {
    const root = body.current;
    if (!root || !page) return;
    let source: Element | null = null;
    let linked: Element[] = [];
    const clear = () => {
      for (const el of linked) el.removeAttribute("data-linked");
      linked = [];
      source = null;
    };
    const link = (event: Event) => {
      const el = event.target instanceof Element ? event.target.closest<HTMLElement>("[data-file-step], [data-step]") : null;
      if (source === el) return;
      clear();
      if (!el || el.closest(".ghost")) return;
      source = el;
      const step = el.dataset.fileStep ?? el.dataset.step;
      if (!step) return;
      const key = CSS.escape(step);
      if (el.dataset.fileStep) {
        linked = [...root.querySelectorAll(`.line [data-step="${key}"]`)];
        if (!linked.length) linked = [...root.querySelectorAll(`[data-works~="${key}"] .step-h[aria-expanded=false]`)];
      } else linked = [...root.querySelectorAll(`[data-file-step="${key}"]`)];
      for (const node of linked) node.setAttribute("data-linked", "");
    };
    root.addEventListener("pointerover", link);
    root.addEventListener("pointerleave", clear);
    root.addEventListener("focusin", link);
    root.addEventListener("focusout", clear);
    return () => {
      clear();
      root.removeEventListener("pointerover", link);
      root.removeEventListener("pointerleave", clear);
      root.removeEventListener("focusin", link);
      root.removeEventListener("focusout", clear);
    };
  }, [body, job, page]);
}
