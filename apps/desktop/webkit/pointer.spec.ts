import { expect, test, type Page } from "@playwright/test";
import { answers, ask, below, center, choice, focused, listenBelow, now, onTime, open, plate, reasons, settle, shown, stamps, until } from "./guard";

// Presses with a real pointer. Each test is tagged with the rules it holds:
// with exactly one of them switched off, it must fail.

async function press(page: Page, at: { x: number; y: number }, downAt: number, upAt: number, downSlack?: number): Promise<number> {
  await page.mouse.move(at.x, at.y);
  await until(page, downAt);
  await page.mouse.down();
  await onTime(page, downAt, downSlack);
  await until(page, upAt);
  await page.mouse.up();
  await onTime(page, upAt);
  return (await stamps(page, "pointer", "down")).at(-1)!;
}

test.describe("with motion reduced", () => {
  test.use({ reducedMotion: "reduce" });

  test("a press in the first 550 ms answers nothing; one after it does", { tag: ["@early"] }, async ({ page }) => {
    await open(page);
    const { shownAt } = await ask(page);
    const allow = await center(choice(page, "allow_once"));
    const down = await press(page, allow, shownAt + 300, shownAt + 450);
    expect(down - shownAt).toBeLessThan(550);
    // An assistive technology's click obeys the same 550 ms.
    await until(page, shownAt + 470);
    await choice(page, "allow_once").evaluate((b) => (b as HTMLElement).click());
    await onTime(page, shownAt + 470);
    expect(await answers(page)).toEqual([]);
    expect(await reasons(page)).toContain("early");
    await press(page, allow, shownAt + 800, shownAt + 850);
    expect(await answers(page)).toEqual(["allow_once"]);
  });

  test("the press is judged by when it went down, not by its release", { tag: ["@start", "@early"] }, async ({ page }) => {
    await open(page);
    let { shownAt } = await ask(page);
    const allow = await center(choice(page, "allow_once"));
    // The press goes down 200 ms before the guard opens, so a slow
    // machine still lands it in time; one later than that is reported
    // as late and never as a failure of the rule under test.
    const down = await press(page, allow, shownAt + 350, shownAt + 700, 190);
    expect(down - shownAt).toBeLessThan(550);
    expect(await answers(page)).toEqual([]);
    await page.evaluate(() => window.__sample!.close("guard-q1"));
    ({ shownAt } = await ask(page, { question: "Run the queue tests once more?" }));
    await press(page, await center(choice(page, "allow_once")), shownAt + 600, shownAt + 650);
    expect(await answers(page)).toEqual(["allow_once"]);
  });

  test("Allow sliding under a resting pointer by 354 ms, pressed at 417 and released at 595, answers nothing", { tag: ["@start", "@early"] }, async ({ page }) => {
    await open(page);
    // Where Allow comes to rest, found with a first question that is then closed.
    const first = await ask(page);
    await settle(page, first.shownAt);
    const allow = await center(choice(page, "allow_once"));
    await page.mouse.move(allow.x, allow.y);
    await page.evaluate(() => window.__sample!.close("guard-q1"));
    await page.evaluate(() => {
      // The question slides up into place and stops at 354 ms.
      new MutationObserver((_, o) => {
        const p = document.querySelector<HTMLElement>(".plate[data-request='guard-q2']");
        if (!p) return;
        o.disconnect();
        p.animate([{ transform: "translateY(120px)" }, { transform: "none" }], { duration: 354, easing: "cubic-bezier(0.1, 0.9, 0.2, 1)" });
      }).observe(document.body, { subtree: true, childList: true, attributes: true });
    });
    const { shownAt } = await ask(page);
    const down = await press(page, allow, shownAt + 417, shownAt + 595);
    expect(down - shownAt).toBeLessThan(550);
    expect(await answers(page)).toEqual([]);
  });

  test("an early press is swallowed whole: no focus, nothing underneath, and the next Return answers nothing", { tag: ["@swallow", "@early", "@start"] }, async ({ page }) => {
    await open(page);
    const before = await focused(page);
    await listenBelow(page);
    const { shownAt } = await ask(page);
    const ground = await center(plate(page).locator("h2"));
    await press(page, ground, shownAt + 150, shownAt + 200);
    await press(page, await center(choice(page, "allow_once")), shownAt + 300, shownAt + 350);
    expect(await focused(page)).toBe(before);
    expect(await below(page)).toEqual([]);
    await page.keyboard.press("Enter");
    expect(await answers(page)).toEqual([]);
  });

  test("a box that moved unseen is refused, and the same revision answers once it stands still", { tag: ["@moving"] }, async ({ page }) => {
    await open(page);
    const { shownAt } = await ask(page);
    await settle(page, shownAt);
    // Moved without changing size, so no observer sees it.
    await plate(page).evaluate((p) => { (p as HTMLElement).style.translate = "0 -40px"; });
    await page.mouse.click(...xy(await center(choice(page, "allow_once"))));
    await choice(page, "allow_once").evaluate((b) => (b as HTMLElement).click());
    expect(await answers(page)).toEqual([]);
    expect(await reasons(page)).toContain("moving");
    await until(page, (await now(page)) + 150);
    await page.mouse.click(...xy(await center(choice(page, "allow_once"))));
    expect(await answers(page)).toEqual(["allow_once"]);
  });

  // Each change on its own, with the pointer down on Allow while it comes.
  const changes: [string, Record<string, unknown>][] = [
    ["its revision alone", {}],
    ["the question", { question: "Run the queue tests now?" }],
    ["the command", { action: { kind: "command", target: "atlas", command: "pnpm vitest run src/queue" } }],
    ["a choice's label", { choices: [{ id: "allow_once", label: "Allow" }, { id: "deny", label: "Deny" }] }],
  ];
  for (const [what, change] of changes) {
    test(`a change of ${what} ends a press that is down`, { tag: ["@restart"] }, async ({ page }) => {
      await open(page);
      const { id, shownAt } = await ask(page);
      await settle(page, shownAt);
      await page.mouse.move(...xy(await center(choice(page, "allow_once"))));
      await page.mouse.down();
      await page.evaluate(([r, c]) => window.__sample!.revise(r, c), [id, change] as const);
      await page.waitForFunction((r) => document.querySelector(`.plate[data-request="${r}"]`) && (window.__guardLog ?? []).filter((e) => e.type === "shown").length > 1, id);
      await page.mouse.up();
      expect(await answers(page)).toEqual([]);
      expect(await reasons(page)).toContain("changed");
    });
  }

  test("a changed question waits its own 550 ms", { tag: ["@restart", "@early"] }, async ({ page }) => {
    await open(page);
    const { id, shownAt } = await ask(page);
    await settle(page, shownAt);
    await page.evaluate((r) => window.__sample!.revise(r, {}), id);
    const last = await shown(page, id, shownAt);
    await press(page, await center(choice(page, "allow_once")), last + 250, last + 300);
    expect(await answers(page)).toEqual([]);
    await press(page, await center(choice(page, "allow_once")), last + 700, last + 750);
    expect(await answers(page)).toEqual(["allow_once"]);
  });

  for (const button of ["right", "middle"] as const) {
    test(`the ${button} button answers nothing`, { tag: ["@button"] }, async ({ page }) => {
      await open(page);
      const { shownAt } = await ask(page);
      await settle(page, shownAt);
      const allow = xy(await center(choice(page, "allow_once")));
      await page.mouse.click(...allow, { button });
      await page.keyboard.press("Escape");
      expect(await answers(page)).toEqual([]);
      expect(await reasons(page)).toContain("button");
      await page.mouse.click(...allow);
      expect(await answers(page)).toEqual(["allow_once"]);
    });
  }

  const pointer = (page: Page, type: string, id: number, on: string) => page.evaluate(([t, i, c]) => {
    document.querySelector(`[data-choice="${c}"]`)!.dispatchEvent(new PointerEvent(t, { pointerId: i, isPrimary: false, bubbles: true, composed: true }));
  }, [type, id, on] as const);
  const between: [string, (page: Page) => Promise<void>][] = [
    ["leaving Allow and coming back", async (page) => {
      await page.mouse.move(...xy(await center(plate(page).locator("h2"))), { steps: 3 });
      await page.mouse.move(...xy(await center(choice(page, "allow_once"))), { steps: 3 });
    }],
    ["a second pointer", (page) => pointer(page, "pointerdown", 7, "deny")],
    ["a cancel", async (page) => pointer(page, "pointercancel", await page.evaluate(() => (window as unknown as { __pid: number }).__pid), "allow_once")],
  ];
  for (const [what, act] of between) {
    // A synthetic cancel ends the pointer sequence, but the real mouse
    // still produces a click on release. That click must also be refused.
    const tag = what === "a cancel" ? ["@between", "@sequence"] : ["@between"];
    test(`a pointer press dies on ${what}`, { tag }, async ({ page }) => {
      await open(page);
      const { shownAt } = await ask(page);
      await settle(page, shownAt);
      await page.evaluate(() => document.addEventListener("pointerdown", (e) => { (window as unknown as { __pid: number }).__pid = e.pointerId; }, true));
      const allow = xy(await center(choice(page, "allow_once")));
      await page.mouse.move(...allow);
      await page.mouse.down();
      await act(page);
      await page.mouse.up();
      expect(await answers(page)).toEqual([]);
      await page.mouse.click(...allow);
      expect(await answers(page)).toEqual(["allow_once"]);
    });
  }
});

test("not while it moves: a press after 550 ms on a question still sliding in answers nothing", { tag: ["@moving"] }, async ({ page }) => {
  await open(page, { slow: "4" });
  const { shownAt } = await ask(page);
  // Slowed four times, it is still sliding well after 550 ms. It rises from
  // under the window's edge, so the press waits for the button to be in view,
  // not for a time: a machine that draws few frames brings it up later.
  await page.waitForFunction(() => {
    const b = document.querySelector('.plate [data-choice="allow_once"]')!.getBoundingClientRect();
    return b.bottom < innerHeight - 4;
  }, undefined, { timeout: 12_000 });
  const before = (await plate(page).boundingBox())!.y;
  await page.mouse.click(...xy(await center(choice(page, "allow_once"))));
  expect((await now(page)) - shownAt).toBeGreaterThan(550);
  expect(before - (await plate(page).boundingBox())!.y, "the question had already come to rest").toBeGreaterThan(0);
  expect(await answers(page)).toEqual([]);
  expect(await reasons(page)).toContain("moving");
  await page.emulateMedia({ reducedMotion: "reduce" });
  await page.evaluate(() => window.__sample!.close("guard-q1"));
  const next = await ask(page, { question: "Run the queue tests again?" });
  await settle(page, next.shownAt);
  await page.mouse.click(...xy(await center(choice(page, "allow_once"))));
  expect(await answers(page)).toEqual(["allow_once"]);
});

test("a press on the ground of a question still moving takes no focus and arms nothing", { tag: ["@moving", "@swallow"] }, async ({ page }) => {
  await open(page, { slow: "4", approving: "allow_once" });
  const before = await focused(page);
  const { shownAt } = await ask(page);
  await until(page, shownAt + 1400);
  await page.mouse.click(...xy(await center(plate(page).locator("h2"))));
  await onTime(page, shownAt + 1400);
  expect(await reasons(page)).toContain("moving");
  expect(await focused(page)).toBe(before);
  await page.keyboard.press("Enter");
  expect(await answers(page)).toEqual([]);
});

const xy = (p: { x: number; y: number }): [number, number] => [p.x, p.y];
