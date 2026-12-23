import { useEffect, useLayoutEffect, useRef, type RefObject } from "react";
import { AnswerPress, type Look, type Mods, type Outcome, type Rule } from "./answerGuard";

// The shield over a question: it feeds every press, key and motion of the
// question to AnswerPress and swallows whatever is refused before the page
// can act on it. A refused press takes no focus, and none of its events
// reach anything underneath. The question never takes the focus itself.

export type Via = "pointer" | "key" | "activation";

/** What the shield saw, for the sample build's record; the app build passes nothing. */
export type ShieldEntry =
  | { readonly type: "shown"; readonly request: string; readonly at: number }
  | { readonly type: "event"; readonly request: string; readonly via: Via; readonly phase: string; readonly at: number; readonly outcome: Outcome };

export interface ShieldOptions {
  readonly request: string;
  /** Everything the question draws; any change makes it a new question. */
  readonly signature: string;
  /** True while a spring of the question moves. */
  readonly busy: () => boolean;
  readonly off: ReadonlySet<Rule>;
  readonly approving: string | null;
  readonly onAnswer?: (choice: string, via: Via) => void;
  readonly report?: (e: ShieldEntry) => void;
}

const CHOICE = "[data-choice]";
const ANSWER_KEYS = new Set(["Enter", " "]);
const MODIFIERS = new Set(["Shift", "Alt", "Control", "Meta"]);
const STILL_FRAMES = 12;
// Animations of these alone move nothing.
const QUIET_PROPS = new Set(["color", "background-color", "backgroundColor", "box-shadow", "boxShadow", "outline-color", "outlineColor", "offset", "computedOffset", "composite", "easing"]);

// The pointer's whole sequence, watched from the window, which outlives any
// question: after a press a question took (answered or refused), its
// release and click are swallowed wherever they land, also on the next
// question or through one that has just gone.
const seq = { open: false, pointer: -1, owner: null as HTMLElement | null, off: false };
let modality: "key" | "pointer" = "pointer";
let composing = false;
let installed = false;

function swallow(e: Event): void {
  e.preventDefault();
  e.stopImmediatePropagation();
}

function installWindow(): void {
  if (installed || typeof window === "undefined") return;
  installed = true;
  let cleanup = 0;
  const finish = () => { seq.open = false; seq.owner = null; };
  window.addEventListener("pointerdown", (e) => {
    clearTimeout(cleanup);
    seq.open = true;
    seq.pointer = e.pointerId;
    seq.owner = null;
    modality = "pointer";
  }, true);
  const ends = (e: Event) => {
    if (seq.owner && !seq.off && !(e.target instanceof Node && seq.owner.isConnected && seq.owner.contains(e.target))) swallow(e);
  };
  window.addEventListener("pointerup", (e) => {
    ends(e);
    if (seq.pointer === e.pointerId) cleanup = window.setTimeout(finish, 0);
  }, true);
  // A cancelled touch has no pointerup to end its sequence.
  window.addEventListener("pointercancel", (e) => {
    if (seq.pointer === e.pointerId) finish();
  }, true);
  // The question acted on the pointer's release; the mouse's copy of it is never needed.
  window.addEventListener("mouseup", (e) => { if (seq.owner && !seq.off) swallow(e); }, true);
  window.addEventListener("click", (e) => { if (seq.open && seq.owner && !seq.off) swallow(e); }, true);
  window.addEventListener("keydown", () => { modality = "key"; }, true);
  document.addEventListener("compositionstart", () => { composing = true; }, true);
  document.addEventListener("compositionend", () => { composing = false; }, true);
}

const modsOf = (e: KeyboardEvent | MouseEvent): Mods => ({ shift: e.shiftKey, alt: e.altKey, ctrl: e.ctrlKey, meta: e.metaKey });

type Box = readonly number[];
const sameBox = (a: Box, b: Box) => a.length === b.length && a.every((v, i) => Math.abs(v - b[i]!) < 0.5);

export function useAnswerShield(el: RefObject<HTMLElement | null>, o: ShieldOptions): void {
  const opts = useRef(o);
  opts.current = o;
  const press = useRef<AnswerPress | null>(null);
  press.current ??= new AnswerPress(o.off, o.approving);
  const watch = useRef<() => void>(() => {});

  // A new question, or any change to what it draws: start from nothing and
  // count from the frame that paints it.
  // Switching the rule off keeps only the restart for another question.
  const restartOff = o.off.has("restart");
  const shownId = useRef<string | null>(null);
  useLayoutEffect(() => {
    const p = press.current!;
    if (restartOff && shownId.current === o.request) return;
    shownId.current = o.request;
    p.restart();
    watch.current();
    const f = requestAnimationFrame(() => {
      const at = performance.now();
      p.painted(at);
      opts.current.report?.({ type: "shown", request: opts.current.request, at });
    });
    return () => cancelAnimationFrame(f);
  }, [o.signature, o.request, restartOff]);

  useEffect(() => {
    const node = el.current;
    if (!node) return;
    installWindow();
    const p = press.current!;
    const off = (r: Rule) => opts.current.off.has(r);
    seq.off = off("sequence");

    // What is being answered: the exact command when there is one, else the question.
    const evidence = () => node.querySelector<HTMLElement>(":scope > .plate-in > .cmd") ?? node.querySelector<HTMLElement>("h2, .settled");
    const warning = () => node.querySelector<HTMLElement>(":scope > .plate-in > .inspection-notes");
    const measure = (): Box => {
      const out: number[] = [];
      for (const x of [node, evidence(), warning(), ...node.querySelectorAll<HTMLElement>(CHOICE)]) {
        if (!x) continue;
        const r = x.getBoundingClientRect();
        out.push(r.left, r.top, r.width, r.height);
      }
      return out;
    };

    // Watched every frame while it settles, and only then.
    let last = measure();
    let frame = 0;
    let quiet = 0;
    const tick = () => {
      const now = measure();
      if (!sameBox(now, last) || opts.current.busy()) { last = now; quiet = 0; p.moved(performance.now()); } else quiet++;
      frame = quiet < STILL_FRAMES ? requestAnimationFrame(tick) : 0;
    };
    const start = () => { quiet = 0; if (!frame) frame = requestAnimationFrame(tick); };
    watch.current = start;
    start();

    const animating = () => {
      const list: Animation[] = [];
      if (typeof node.getAnimations === "function") list.push(...node.getAnimations({ subtree: true }));
      for (let a = node.parentElement; a; a = a.parentElement) if (typeof a.getAnimations === "function") list.push(...a.getAnimations());
      return list.some((a) => a.playState === "running" && moves(a));
    };

    // The start of what is being answered must be in view: its first line,
    // inside the question's own scrolled view and inside the window.
    const visible = (): boolean => {
      const ev = evidence();
      if (!ev || (ev.querySelector("pre")?.scrollTop ?? 0) !== 0) return false;
      const r = ev.getBoundingClientRect();
      const v = node.getBoundingClientRect();
      const top = Math.max(v.top, 0) - 0.5;
      const bottom = Math.min(v.bottom, window.innerHeight) + 0.5;
      const note = warning()?.getBoundingClientRect();
      if (note && (note.top < top || note.bottom > bottom)) return false;
      return r.width > 0 && r.top >= top && r.top + Math.min(r.height, 20) <= bottom;
    };

    // The box can move with no observer seeing it; compare with what was last seen.
    const look = (point: { x: number; y: number } | null, target: HTMLElement | null): Look => {
      const now = measure();
      let still = !opts.current.busy() && !animating();
      if (!sameBox(now, last)) { last = now; still = false; p.moved(performance.now()); start(); }
      const hit = point ? document.elementFromPoint(point.x, point.y) : null;
      const onTarget = !point || (!!hit && (target ? target.contains(hit) : node.contains(hit)));
      return { still, evidence: visible(), onTarget };
    };

    const choiceOf = (t: EventTarget | null): HTMLElement | null =>
      t instanceof Element ? (t.closest<HTMLElement>(CHOICE) as HTMLElement | null) : null;
    const tell = (via: Via, phase: string, at: number, outcome: Outcome) => {
      opts.current.report?.({ type: "event", request: opts.current.request, via, phase, at, outcome });
      if (outcome.kind === "answer") opts.current.onAnswer?.(outcome.choice, via);
    };

    let swallowing: number | null = null;
    let heldEl: HTMLElement | null = null;

    let pressedHere = false;
    const onPointerDown = (e: PointerEvent) => {
      swallowing = null;
      pressedHere = true;
      const c = choiceOf(e.target);
      const button = e.ctrlKey ? 2 : e.button;
      const r = p.pointerDown(e.pointerId, button, e.timeStamp, c?.dataset.choice ?? null, look({ x: e.clientX, y: e.clientY }, c));
      tell("pointer", "down", e.timeStamp, r);
      heldEl = r.kind === "held" ? c : null;
      if (r.kind === "refused") {
        seq.owner = node;
        if (!off("swallow")) { swallowing = e.pointerId; swallow(e); }
      } else if (r.kind === "held") seq.owner = node;
    };
    const onMouseDown = (e: MouseEvent) => {
      if (swallowing !== null) swallow(e);
      // A click on Send must not blur the field being submitted halfway
      // through the press. An actual focus change still cancels the press.
      else if (heldEl && node.contains(document.activeElement) && document.activeElement?.matches("textarea, input")) e.preventDefault();
    };
    const onPointerUp = (e: PointerEvent) => {
      if (swallowing === e.pointerId) { swallow(e); return; }
      if (!pressedHere) return;
      pressedHere = false;
      const r = p.pointerUp(e.pointerId, e.timeStamp, look({ x: e.clientX, y: e.clientY }, heldEl));
      heldEl = null;
      tell("pointer", "up", e.timeStamp, r);
    };
    const onMouseUp = (e: MouseEvent) => { if (swallowing !== null) swallow(e); };
    const onClick = (e: MouseEvent) => {
      if (seq.open) {
        if (swallowing !== null) swallow(e);
        return;
      }
      // The window may already have swallowed the previous pointer's
      // click. Its refusal must not consume a later assistive activation.
      const c = choiceOf(e.target);
      if (c && e.detail !== 0 && !off("sequence")) {
        // A delayed mouse click still belongs to its original press.
        swallow(e);
        return;
      }
      const at = e.timeStamp;
      if (c) {
        swallow(e);
        tell("activation", "click", at, p.activate(at, c.dataset.choice!, look(null, c)));
        return;
      }
      const r = p.quiet(at, look(null, null));
      if (r.kind === "refused") { tell("activation", "click", at, r); swallow(e); }
    };
    const onLeave = (e: PointerEvent) => {
      if (heldEl && e.target === heldEl && !(e.relatedTarget instanceof Node && heldEl.contains(e.relatedTarget))) p.cancel("left");
    };
    const onLost = () => p.cancel("pointer");

    const onKey = (e: KeyboardEvent) => {
      if (!ANSWER_KEYS.has(e.key)) return;
      const c = choiceOf(e.target);
      const onGround = e.target === node;
      if (!c && !onGround) return;
      e.preventDefault();
      // Without the rule, the question takes the key before the button
      // whenever it has a choice of its own to press.
      const target = c && !(off("focused") && opts.current.approving) ? c.dataset.choice! : null;
      const phase = e.type === "keyup" ? "up" : e.repeat ? "repeat" : "down";
      const r = p.key({ phase, key: e.key, mods: modsOf(e), at: e.timeStamp, composing: composing || e.isComposing || e.keyCode === 229, target }, look(null, null));
      tell("key", phase, e.timeStamp, r);
    };

    const onFocusIn = () => p.arm(modality);
    const onFocusOut = (e: FocusEvent) => {
      p.cancel("focus");
      if (!(e.relatedTarget instanceof Node && node.contains(e.relatedTarget))) p.disarm();
    };
    const onEdit = () => { p.cancel("changed"); start(); };
    const onComposition = () => p.cancel("composing");
    const onWindowKey = (e: KeyboardEvent) => { if (MODIFIERS.has(e.key)) p.cancel("key"); };
    // Only the window's own focus, not that of an element inside it.
    let front = 0;
    const leaveWindow = () => {
      cancelAnimationFrame(front);
      p.blur();
    };
    const onBlur = (e: Event) => { if (e.target === window) leaveWindow(); };
    const onFocus = (e: Event) => {
      if (e.target !== window) return;
      cancelAnimationFrame(front);
      front = requestAnimationFrame(() => p.front(performance.now()));
    };
    const onVisibility = () => { if (document.visibilityState === "hidden") leaveWindow(); };
    const onMotion = (e: Event) => { if (e.target instanceof Node && (e.target.contains(node) || node.contains(e.target))) start(); };
    const ro = typeof ResizeObserver === "undefined" ? null : new ResizeObserver(start);
    ro?.observe(node);
    if (node.parentElement) ro?.observe(node.parentElement);
    if (!document.hasFocus()) p.blur();

    const on: [EventTarget, string, EventListener][] = [
      [node, "pointerdown", onPointerDown as EventListener], [node, "mousedown", onMouseDown as EventListener],
      [node, "pointerup", onPointerUp as EventListener], [node, "mouseup", onMouseUp as EventListener],
      [node, "click", onClick as EventListener], [node, "pointerout", onLeave as EventListener],
      [node, "pointercancel", onLost], [node, "lostpointercapture", onLost],
      [node, "input", onEdit],
      [node, "keydown", onKey as EventListener], [node, "keyup", onKey as EventListener],
      [node, "focusin", onFocusIn], [node, "focusout", onFocusOut as EventListener],
      [document, "compositionstart", onComposition], [document, "compositionupdate", onComposition],
      [window, "keydown", onWindowKey as EventListener],
      [document, "visibilitychange", onVisibility], [window, "resize", start], [window, "scroll", start],
      [document, "transitionrun", onMotion], [document, "animationstart", onMotion],
    ];
    for (const [t, name, f] of on) t.addEventListener(name, f, true);
    window.addEventListener("blur", onBlur);
    window.addEventListener("focus", onFocus);
    return () => {
      for (const [t, name, f] of on) t.removeEventListener(name, f, true);
      window.removeEventListener("blur", onBlur);
      window.removeEventListener("focus", onFocus);
      ro?.disconnect();
      cancelAnimationFrame(frame);
      cancelAnimationFrame(front);
      watch.current = () => {};
    };
  }, [el]);
}

function moves(a: Animation): boolean {
  const effect = a.effect;
  if (!(effect instanceof KeyframeEffect)) return true;
  return effect.getKeyframes().some((k) => Object.keys(k).some((prop) => !QUIET_PROPS.has(prop)));
}
