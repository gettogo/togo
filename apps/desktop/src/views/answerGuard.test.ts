import { describe, expect, it } from "vitest";
import { AnswerPress, GUARD_MS, QUIET_MS, RULES, type KeyInput, type Look, type Rule } from "./answerGuard";

const ok: Look = { still: true, evidence: true, onTarget: true };
const none = { shift: false, alt: false, ctrl: false, meta: false };
const key = (phase: KeyInput["phase"], at: number, more: Partial<KeyInput> = {}): KeyInput =>
  ({ phase, key: "Enter", mods: none, at, composing: false, target: "allow", ...more });

function shown(off: Rule[] = [], approving: string | null = null): AnswerPress {
  const p = new AnswerPress(new Set(off), approving);
  p.restart();
  p.painted(1000);
  return p;
}
const T = 1000 + GUARD_MS;
const reason = (o: { kind: string; reason?: string }) => (o.kind === "refused" ? o.reason : o.kind);

describe("a pointer press", () => {
  it("is refused before the question is painted, and in its first 550 ms", () => {
    const p = new AnswerPress();
    expect(reason(p.pointerDown(1, 0, 5000, "allow", ok))).toBe("early");
    p.painted(1000);
    expect(reason(p.pointerDown(1, 0, T - 1, "allow", ok))).toBe("early");
    expect(reason(p.pointerDown(1, 0, T, "allow", ok))).toBe("held");
    expect(p.pointerUp(1, T + 80, ok)).toEqual({ kind: "answer", choice: "allow" });
  });

  it("is judged by when it went down, not by its release", () => {
    const p = shown();
    expect(reason(p.pointerDown(1, 0, T - 50, "allow", ok))).toBe("early");
    expect(reason(p.pointerUp(1, T + 150, ok))).toBe("unmatched");
  });

  it("waits for a quiet interval after motion, and dies when the question moves under it", () => {
    const p = shown();
    p.moved(T + 100);
    expect(reason(p.pointerDown(1, 0, T + 100 + QUIET_MS - 1, "allow", ok))).toBe("moving");
    expect(reason(p.pointerDown(1, 0, T + 200, "allow", { ...ok, still: false }))).toBe("moving");
    expect(reason(p.pointerDown(1, 0, T + 200, "allow", ok))).toBe("held");
    p.moved(T + 250);
    expect(reason(p.pointerUp(1, T + 300, ok))).toBe("moving");
  });

  it("counts only the primary button, one pointer, ending on its own target", () => {
    const p = shown();
    expect(reason(p.pointerDown(1, 2, T, "allow", ok))).toBe("button");
    p.pointerDown(1, 0, T, "allow", ok);
    expect(reason(p.pointerDown(2, 0, T + 10, "deny", ok))).toBe("held");
    expect(reason(p.pointerUp(1, T + 20, ok))).toBe("unmatched");
    p.pointerDown(1, 0, T + 30, "allow", ok);
    expect(reason(p.pointerUp(1, T + 40, { ...ok, onTarget: false }))).toBe("target");
    p.pointerDown(1, 0, T + 50, "allow", ok);
    p.cancel("left");
    expect(reason(p.pointerUp(1, T + 60, ok))).toBe("left");
  });

  it("needs the evidence in view at both ends", () => {
    const p = shown();
    expect(reason(p.pointerDown(1, 0, T, "allow", { ...ok, evidence: false }))).toBe("hidden");
    p.pointerDown(1, 0, T, "allow", ok);
    expect(reason(p.pointerUp(1, T + 10, { ...ok, evidence: false }))).toBe("hidden");
  });

  it("answers once per question, and a change starts over", () => {
    const p = shown();
    p.pointerDown(1, 0, T, "allow", ok);
    expect(p.pointerUp(1, T + 10, ok).kind).toBe("answer");
    expect(reason(p.activate(T + 11, "allow", ok))).toBe("spent");
    p.pointerDown(1, 0, T + 20, "allow", ok);
    p.restart();
    expect(reason(p.pointerUp(1, T + 30, ok))).toBe("unmatched");
    p.painted(5000);
    expect(reason(p.activate(5000 + GUARD_MS - 1, "allow", ok))).toBe("early");
    expect(p.activate(5000 + GUARD_MS, "allow", ok).kind).toBe("answer");
  });

  it("is refused in a window in the background and before its first frame in front", () => {
    const p = shown();
    p.blur();
    expect(reason(p.pointerDown(1, 0, T, "allow", ok))).toBe("background");
    p.front(T + 100);
    expect(reason(p.pointerDown(1, 0, T + 99, "allow", ok))).toBe("background");
    expect(reason(p.pointerDown(1, 0, T + 100, "allow", ok))).toBe("held");
  });
});

describe("a key", () => {
  it("acts on its release, matched to its own admitted press within 550 ms", () => {
    const p = shown();
    expect(reason(p.key(key("down", T), ok))).toBe("held");
    expect(p.key(key("up", T + 90), ok)).toEqual({ kind: "answer", choice: "allow" });
    const q = shown();
    q.key(key("down", T), ok);
    expect(reason(q.key(key("up", T + GUARD_MS), ok))).toBe("late");
    q.key(key("down", T), ok);
    expect(reason(q.key(key("up", T + 10, { key: " " }), ok))).toBe("unmatched");
    q.key(key("down", T), ok);
    expect(reason(q.key(key("up", T + 10, { target: "deny" }), ok))).toBe("unmatched");
  });

  it("is refused early, held, with a modifier at either end, or while composing", () => {
    const p = shown();
    expect(reason(p.key(key("down", T - 1), ok))).toBe("early");
    p.key(key("down", T), ok);
    expect(reason(p.key(key("repeat", T + 30), ok))).toBe("repeat");
    expect(reason(p.key(key("up", T + 60), ok))).toBe("repeat");
    expect(reason(p.key(key("down", T, { mods: { ...none, shift: true } }), ok))).toBe("modifier");
    p.key(key("down", T), ok);
    expect(reason(p.key(key("up", T + 10, { mods: { ...none, meta: true } }), ok))).toBe("modifier");
    expect(reason(p.key(key("down", T, { composing: true }), ok))).toBe("composing");
    p.key(key("down", T), ok);
    p.cancel("composing");
    expect(reason(p.key(key("up", T + 10), ok))).toBe("composing");
  });

  it("on the question's ground presses only a named choice, and only when a key brought the focus", () => {
    const ground = { target: null };
    const p = shown([], null);
    p.arm("key");
    expect(reason(p.key(key("down", T, ground), ok))).toBe("no-default");
    const q = shown([], "allow");
    q.arm("pointer");
    expect(reason(q.key(key("down", T, ground), ok))).toBe("unarmed");
    q.arm("key");
    q.key(key("down", T, ground), ok);
    expect(q.key(key("up", T + 10, ground), ok)).toEqual({ kind: "answer", choice: "allow" });
    q.restart();
    expect(q.armedBy).toBeNull();
  });
});

describe("switching one rule off", () => {
  it("lets exactly what that rule refuses through", () => {
    expect(shown(["early"]).pointerDown(1, 0, 1100, "allow", ok).kind).toBe("held");
    expect(shown(["button"]).pointerDown(1, 2, T, "allow", ok).kind).toBe("held");
    const start = shown(["start"]);
    start.pointerDown(1, 0, T - 100, "allow", ok);
    expect(start.pointerUp(1, T + 100, ok).kind).toBe("answer");
    const release = shown(["release"]);
    release.key(key("down", T), ok);
    expect(release.key(key("up", T + GUARD_MS + 400), ok).kind).toBe("answer");
    const between = shown(["between"]);
    between.pointerDown(1, 0, T, "allow", ok);
    between.blur();
    between.front(T);
    expect(between.pointerUp(1, T + 10, ok).kind).toBe("answer");
  });

  it("names every rule as a tag of a test in the WebKit suite", () => {
    const specs = import.meta.glob<string>("../../webkit/*.spec.ts", { query: "?raw", import: "default", eager: true });
    const text = Object.values(specs).join("\n");
    expect(text.length).toBeGreaterThan(0);
    for (const r of RULES) expect(text, r).toContain(`"@${r}"`);
  });
});
