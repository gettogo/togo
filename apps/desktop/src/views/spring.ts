// Critically damped springs, retargetable from the live value and speed, so
// a motion can be turned around halfway without a jump. Each one moves only
// transform or opacity, or the height of the question while it folds. Under
// reduced motion a spring lands at once.

// In development and the sample build, ?slow=4 runs every spring four times slower, to look at a motion.
export const SLOW = (import.meta.env.DEV || import.meta.env.MODE === "sample") && typeof location !== "undefined" ? Math.max(1, Number(new URLSearchParams(location.search).get("slow")) || 1) : 1;

export const reducedMotion = (): boolean =>
  typeof matchMedia !== "undefined" && matchMedia("(prefers-reduced-motion: reduce)").matches;

export class Spring {
  x: number;
  v = 0;
  target: number;
  private frame = 0;
  private last: number | null = null;

  constructor(value: number, private readonly apply: (x: number) => void, private response = 0.5, private readonly done?: () => void) {
    this.x = this.target = value;
  }

  get resting(): boolean {
    return this.x === this.target && this.v === 0;
  }

  /** Jumps to a value and stops. */
  set(value: number): void {
    this.stop();
    this.x = this.target = value;
    this.v = 0;
    this.apply(value);
  }

  /** Moves toward a target from wherever it is now. */
  to(target: number, response = this.response): void {
    this.target = target;
    this.response = response;
    if (reducedMotion() || typeof requestAnimationFrame === "undefined") { this.set(target); this.done?.(); return; }
    if (!this.frame) { this.last = null; this.frame = requestAnimationFrame(this.step); }
  }

  stop(): void {
    if (this.frame && typeof cancelAnimationFrame !== "undefined") cancelAnimationFrame(this.frame);
    this.frame = 0;
  }

  private step = (t: number): void => {
    const dt = Math.min(1 / 30, this.last === null ? 1 / 60 : (t - this.last) / 1000) / SLOW;
    this.last = t;
    const w = (2 * Math.PI) / this.response;
    const x0 = this.x - this.target;
    const b = this.v + w * x0;
    const e = Math.exp(-w * dt);
    this.x = this.target + (x0 + b * dt) * e;
    this.v = (this.v - w * b * dt) * e;
    if (Math.abs(this.x - this.target) < 0.05 && Math.abs(this.v) < 0.5) { this.x = this.target; this.v = 0; }
    this.apply(this.x);
    if (this.resting) { this.frame = 0; this.done?.(); return; }
    this.frame = requestAnimationFrame(this.step);
  };
}
