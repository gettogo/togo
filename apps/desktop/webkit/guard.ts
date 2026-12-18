import { expect, type Locator, type Page } from "@playwright/test";
import type { GuardRecord } from "../src/views/StandIn";

// Helpers for driving the sample build like a person would: real pointer
// and key events from the browser, at times measured from the frame that
// painted the question, on the page's own clock.

export const UNGUARD = process.env.UNGUARD ?? "";

/** Opens the job with a question slot, with the rule under test switched off when asked. */
export async function open(page: Page, query: Record<string, string> = {}): Promise<void> {
  const q = new URLSearchParams({ at: "0", open: "c05", ...query, ...(UNGUARD ? { unguard: UNGUARD } : {}) });
  await page.goto(`/?${q}`);
  await page.waitForFunction(() => !!window.__sample);
  await expect(page.locator(".compose textarea")).toBeVisible();
}

export const log = (page: Page): Promise<GuardRecord[]> => page.evaluate(() => window.__guardLog ?? []);

/** The choices that would have been sent, in order. */
export async function answers(page: Page): Promise<string[]> {
  return (await log(page)).flatMap((e) => (e.type === "answer" ? [e.choice] : []));
}

/** Every reason the guard refused something, in order. */
export async function reasons(page: Page): Promise<string[]> {
  return (await log(page)).flatMap((e) => (e.type === "event" && e.outcome.kind === "refused" ? [e.outcome.reason] : []));
}

/** Asks a question and returns its id and the time of the frame that painted it. */
export async function ask(page: Page, changes: Record<string, unknown> = {}): Promise<{ id: string; shownAt: number }> {
  const id = await page.evaluate((c) => window.__sample!.ask(c), changes);
  return { id, shownAt: await shown(page, id) };
}

/** Waits for the next painted frame of this question after `after` and returns its time. */
export async function shown(page: Page, id: string, after = -1): Promise<number> {
  const h = await page.waitForFunction(([r, a]) => [...(window.__guardLog ?? [])].reverse().find((e) => e.type === "shown" && e.request === r && e.at > a)?.at, [id, after] as const, { timeout: 5000 });
  return (await h.jsonValue()) as number;
}

/** Returns once the page's clock has reached t. */
export async function until(page: Page, t: number): Promise<void> {
  await page.evaluate((t) => new Promise<void>((done) => { const f = () => (performance.now() >= t ? done() : setTimeout(f, 1)); f(); }), t);
}

export const now = (page: Page): Promise<number> => page.evaluate(() => performance.now());

/** What a test says when the machine did not let it act at the moment it meant to. */
export const LATE = "too slow to act on time";

/**
 * Fails the test as late when the page's clock is well past t. A press or
 * click meant for a moment before one of the guard's limits proves nothing
 * once it lands after it, so the test stops here and does not report what the
 * guard then did. The matrix runs such a test again.
 */
export async function onTime(page: Page, t: number, slack = 75): Promise<void> {
  const over = (await now(page)) - t;
  if (over > slack) throw new Error(`${LATE}: ${Math.round(over)} ms after the moment the test meant`);
}

export const plate = (page: Page): Locator => page.locator(".plate").first();
export const choice = (page: Page, id: string): Locator => page.locator(`.plate [data-choice="${id}"]`);

export async function center(l: Locator): Promise<{ x: number; y: number }> {
  const b = (await l.boundingBox())!;
  return { x: b.x + b.width / 2, y: b.y + b.height / 2 };
}

/** The time stamps of the guard's events of one kind, to check that a test pressed when it meant to. */
export async function stamps(page: Page, via: string, phase: string): Promise<number[]> {
  return (await log(page)).flatMap((e) => (e.type === "event" && e.via === via && e.phase === phase ? [e.at] : []));
}

/** Records every event that gets past the question to the page underneath it. */
export async function listenBelow(page: Page): Promise<void> {
  await page.evaluate(() => {
    const w = window as unknown as { __below: string[] };
    w.__below = [];
    for (const t of ["pointerdown", "mousedown", "pointerup", "mouseup", "click"]) {
      document.addEventListener(t, (e) => { w.__below.push(`${t}:${(e.target as Element).closest?.(".plate") ? "plate" : "elsewhere"}`); });
    }
  });
}
export const below = (page: Page): Promise<string[]> => page.evaluate(() => (window as unknown as { __below: string[] }).__below);

/** The element with the focus, named well enough to compare. */
export const focused = (page: Page): Promise<string> =>
  page.evaluate(() => { const a = document.activeElement; return a ? `${a.tagName}.${a.className}${(a as HTMLElement).dataset?.choice ?? ""}` : "none"; });

/** Waits until the question has stood still for a while after it was shown. */
export async function settle(page: Page, shownAt: number, ms = 700): Promise<void> {
  await until(page, shownAt + ms);
}
