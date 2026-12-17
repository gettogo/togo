// The rules that keep a question from being answered by accident, kept
// apart from the page so each can be checked on its own. Every time here
// is an event's own time stamp on the window's clock (performance.now):
// a press is judged by when it went down, never by when a handler ran.
//
// shownAt is the frame in which this window painted the question, taken in
// the window. The time the native side pushed the record proves nothing
// about what was on screen (a reload, a hidden window, a late script), so
// it is never used here. The native side checks again with its own clock;
// that is a second, coarser check and does not replace this one.

/** Nothing counts in the first moment after a question appears or changes. */
export const GUARD_MS = 550;
/** Motion has ended only after a quiet interval longer than one frame at 30 Hz. */
export const QUIET_MS = 60;

/** Every rule by name. The sample build can switch one off to show that its test fails. */
export const RULES = [
  "early", "moving", "start", "swallow", "sequence", "restart", "modifier", "composing", "repeat",
  "release", "between", "button", "focused", "armed", "background", "once", "activation", "evidence",
] as const;
export type Rule = (typeof RULES)[number];

export const isRule = (s: string): s is Rule => (RULES as readonly string[]).includes(s);

export type Reason =
  | "early" | "moving" | "background" | "hidden" | "spent" | "button" | "modifier" | "composing"
  | "repeat" | "late" | "unmatched" | "unarmed" | "no-default" | "ground" | "activation" | "target"
  | "changed" | "blur" | "focus" | "left" | "pointer" | "key";

export type Outcome =
  | { readonly kind: "answer"; readonly choice: string }
  | { readonly kind: "held" }
  | { readonly kind: "admitted" }
  | { readonly kind: "refused"; readonly reason: Reason };

/** What the window sees at the moment of an event. */
export interface Look {
  /** Nothing of the question moves now: no spring, no animation, the box where it was last seen. */
  readonly still: boolean;
  /** The text that shows what is being answered (the command, or the question) can be read. */
  readonly evidence: boolean;
  /** The element really under the point is the one pressed. */
  readonly onTarget: boolean;
}

export interface Mods {
  readonly shift: boolean;
  readonly alt: boolean;
  readonly ctrl: boolean;
  readonly meta: boolean;
}

export interface KeyInput {
  readonly phase: "down" | "repeat" | "up";
  readonly key: string;
  readonly mods: Mods;
  readonly at: number;
  readonly composing: boolean;
  /** The focused choice, or null for the question's ground. */
  readonly target: string | null;
}

type Held =
  | { readonly kind: "pointer"; readonly id: number; readonly target: string; readonly at: number }
  | { readonly kind: "key"; readonly key: string; readonly target: string | null; readonly at: number };

const NO_RULES: ReadonlySet<Rule> = new Set();
const refused = (reason: Reason): Outcome => ({ kind: "refused", reason });
const anyMod = (m: Mods) => m.shift || m.alt || m.ctrl || m.meta;

/**
 * One presentation of a question. A new one, or restart(), begins from
 * nothing: no press held, not armed, nothing answered, and not shown until
 * painted() names the frame.
 */
export class AnswerPress {
  shownAt = Number.POSITIVE_INFINITY;
  restingAt = Number.NEGATIVE_INFINITY;
  /** The first frame drawn after the window came to the front. */
  activeAt = Number.NEGATIVE_INFINITY;
  background = false;
  spent = false;
  /** How the focus came to the question; only a key arms Return on its ground. */
  armedBy: "key" | "pointer" | null = null;
  private held: Held | null = null;
  private killed: Reason | null = null;

  /**
   * @param approving the choice Return on the question's ground would press,
   *   only when the record names one; null presses nothing.
   */
  constructor(readonly off: ReadonlySet<Rule> = NO_RULES, readonly approving: string | null = null) {}

  /** Anything the question draws changed: it is a new question. */
  restart(): void {
    this.shownAt = Number.POSITIVE_INFINITY;
    this.spent = false;
    this.armedBy = null;
    this.cancel("changed", "restart");
  }

  painted(at: number): void {
    this.shownAt = at;
  }

  /** Something of the question moved in the frame at this time. */
  moved(at: number): void {
    if (this.off.has("moving")) return;
    this.restingAt = Math.max(this.restingAt, at + QUIET_MS);
    this.cancel("moving", "moving");
  }

  blur(): void {
    this.background = true;
    this.cancel("blur", "between");
  }

  /** The window is in front again, from the first frame drawn after that. */
  front(frameAt: number): void {
    this.background = false;
    this.activeAt = frameAt;
  }

  arm(by: "key" | "pointer"): void {
    this.armedBy = by;
  }

  disarm(): void {
    this.armedBy = null;
  }

  /** A press dies on anything between its two ends. */
  cancel(reason: Reason, rule: Rule = "between"): void {
    if (this.off.has(rule) || !this.held) return;
    this.held = null;
    this.killed = reason;
  }

  get holding(): "pointer" | "key" | null {
    return this.held?.kind ?? null;
  }

  admits(at: number, look: Look): Outcome {
    if (this.spent && !this.off.has("once")) return refused("spent");
    if (!this.off.has("background") && (this.background || at < this.activeAt)) return refused("background");
    if (!this.off.has("early") && !(at >= this.shownAt + GUARD_MS)) return refused("early");
    if (!this.off.has("moving") && (!look.still || at < this.restingAt)) return refused("moving");
    if (!this.off.has("evidence") && !look.evidence) return refused("hidden");
    return { kind: "admitted" };
  }

  /**
   * A press on anything of the question that is not a choice (its ground,
   * a copy button, another question's row) only has to wait for it to stand still.
   */
  quiet(at: number, look: Look): Outcome {
    if (!this.off.has("early") && !(at >= this.shownAt + GUARD_MS)) return refused("early");
    if (!this.off.has("moving") && (!look.still || at < this.restingAt)) return refused("moving");
    return { kind: "admitted" };
  }

  /** A pointer goes down on a choice, or on the question's ground when target is null. */
  pointerDown(id: number, button: number, at: number, target: string | null, look: Look): Outcome {
    // A second pointer, or a key, while one press is held ends that press.
    if (this.held) {
      if (this.off.has("between")) return { kind: "admitted" };
      this.cancel("pointer");
    }
    this.killed = null;
    if (button !== 0 && !this.off.has("button")) return refused("button");
    if (target === null) return this.quiet(at, look);
    if (!this.off.has("start")) {
      const v = this.admits(at, look);
      if (v.kind === "refused") return v;
    }
    if (!look.onTarget && !this.off.has("between")) return refused("target");
    this.held = { kind: "pointer", id, target, at };
    return { kind: "held" };
  }

  pointerUp(id: number, at: number, look: Look): Outcome {
    const h = this.held;
    if (h?.kind === "pointer") this.held = null;
    if (h?.kind !== "pointer" || h.id !== id) return refused(this.killed ?? "unmatched");
    const v = this.admits(at, look);
    if (v.kind === "refused") return v;
    if (!look.onTarget && !this.off.has("between")) return refused("target");
    return this.answer(h.target);
  }

  /** A click with no pointer going down before it, as an assistive technology sends. */
  activate(at: number, target: string, look: Look): Outcome {
    if (this.off.has("activation")) return refused("activation");
    const v = this.admits(at, look);
    return v.kind === "refused" ? v : this.answer(target);
  }

  /** Return or Space. Only a release that matches its own admitted press acts. */
  key(k: KeyInput, look: Look): Outcome {
    const began = this.held?.kind === "key" ? this.held : null;
    if (k.phase === "repeat") {
      if (this.off.has("repeat")) return began ? { kind: "held" } : refused(this.killed ?? "unmatched");
      this.held = null;
      this.killed = "repeat";
      return refused("repeat");
    }
    if (k.phase === "down") {
      if (this.held) {
        if (this.off.has("between")) return { kind: "admitted" };
        this.cancel("key");
      }
      this.killed = null;
      const v = this.checkKey(k, look, !this.off.has("start"));
      if (v.kind === "refused") return v;
      this.held = { kind: "key", key: k.key, target: k.target, at: k.at };
      return { kind: "held" };
    }
    if (began) this.held = null;
    if (!began) return refused(this.killed ?? "unmatched");
    const v = this.checkKey(k, look, true);
    if (v.kind === "refused") return v;
    if (!this.off.has("release")) {
      if (began.key !== k.key || began.target !== k.target) return refused("unmatched");
      if (k.at - began.at >= GUARD_MS || k.at < began.at) return refused("late");
    }
    return this.answer(k.target ?? this.approving!);
  }

  private checkKey(k: KeyInput, look: Look, judge: boolean): Outcome {
    if (k.composing && !this.off.has("composing")) return refused("composing");
    if (anyMod(k.mods) && !this.off.has("modifier")) return refused("modifier");
    if (k.target === null) {
      if (this.armedBy !== "key" && !this.off.has("armed")) return refused("unarmed");
      if (this.approving === null) return refused("no-default");
    }
    return judge ? this.admits(k.at, look) : { kind: "admitted" };
  }

  private answer(choice: string): Outcome {
    if (!this.off.has("once")) this.spent = true;
    this.held = null;
    return { kind: "answer", choice };
  }
}
