import { expect, test, type Page } from "@playwright/test";
import { answers, ask, below, center, choice, focused, listenBelow, now, open, plate, reasons, settle, shown, until } from "./guard";

// The question within the window: what follows a press, clicks without a
// pointer, what is in view, a window in the background, and typing.

test.use({ reducedMotion: "reduce" });

const wait = async (page: Page, ms: number) => until(page, (await now(page)) + ms);
const xy = (p: { x: number; y: number }): [number, number] => [p.x, p.y];

// WebKit itself drops the click when the question it went down on has just
// closed, so only the next question shows the rule red without it.
for (const [then, where] of [["next", "the next question"], ["dismiss", "a question just closed"]]) {
  test(`the click that follows a counted release does not reach ${where}`, { tag: then === "next" ? ["@sequence"] : [] }, async ({ page }) => {
    await open(page, { then: then! });
    const { shownAt } = await ask(page);
    await settle(page, shownAt);
    await listenBelow(page);
    await page.mouse.click(...xy(await center(choice(page, "allow_once"))));
    expect(await answers(page)).toEqual(["allow_once"]);
    expect(await below(page)).not.toContainEqual(expect.stringMatching(/^(mouseup|click):/));
  });
}

test("a listed answer consumes the mouse events after its button is removed", { tag: ["@sequence"] }, async ({ page }) => {
  await open(page, { then: "next" });
  const { shownAt } = await ask(page, { question: "Which branch?", action: { kind: "question", target: "atlas" },
    choices: [{ id: "branch", label: "Release" }, { id: "other", label: "Main" }] });
  await settle(page, shownAt);
  await listenBelow(page);
  // WebKit can omit both compatibility events when it loses the old
  // button. Supply them at the same coordinates before this press ends.
  await page.evaluate(() => {
    window.addEventListener("pointerup", ({ clientX, clientY }) => {
      const target = document.elementFromPoint(clientX, clientY)!;
      for (const type of ["mouseup", "click"]) {
        target.dispatchEvent(new MouseEvent(type, { bubbles: true, cancelable: true, clientX, clientY, detail: 1 }));
      }
      document.body.dataset.compatibilitySent = "yes";
    }, { once: true });
  });
  await page.mouse.click(...xy(await center(choice(page, "branch"))));
  await expect(page.locator("body")).toHaveAttribute("data-compatibility-sent", "yes");
  await expect(choice(page, "branch")).toHaveCount(0);
  await expect(choice(page, "allow_once")).toBeVisible();
  expect(await answers(page)).toEqual(["branch"]);
  expect(await below(page)).not.toContainEqual(expect.stringMatching(/^(mouseup|click):/));
});

const click = (page: Page) => choice(page, "allow_once").evaluate((b) => (b as HTMLElement).click());

test("a click with no pointer, as a screen reader sends, answers once and not twice", { tag: ["@activation", "@once"] }, async ({ page }) => {
  await open(page);
  const { shownAt } = await ask(page);
  await settle(page, shownAt);
  await click(page);
  expect(await answers(page)).toEqual(["allow_once"]);
  await click(page);
  expect(await answers(page)).toEqual(["allow_once"]);
  expect(await reasons(page)).toContain("spent");
});

test("the click that can follow a key that answered answers nothing", { tag: ["@once"] }, async ({ page }) => {
  await open(page);
  const { shownAt } = await ask(page);
  await settle(page, shownAt);
  await choice(page, "allow_once").focus();
  await page.keyboard.press("Enter");
  await click(page);
  expect(await answers(page)).toEqual(["allow_once"]);
});

test("an answer needs the command in view; scrolled back, the same revision answers", { tag: ["@evidence"] }, async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 420 });
  await open(page);
  // Ten more questions of the job, listed under the first, make the question scroll.
  const id = await page.evaluate(() => { const first = window.__sample!.ask(); for (let i = 0; i < 10; i++) window.__sample!.ask({ question: `Delete cache ${i}?` }); return first; });
  await expect(plate(page).locator(".others li")).toHaveCount(10);
  await settle(page, await shown(page, id), 900);
  // The first line of the command goes out of view above, while Allow stays in it.
  const hid = await plate(page).evaluate((p) => {
    const cmd = p.querySelector(".cmd")!.getBoundingClientRect();
    p.scrollTop = cmd.top - p.getBoundingClientRect().top + 24;
    const allow = p.querySelector("[data-choice='allow_once']")!.getBoundingClientRect();
    return allow.top >= p.getBoundingClientRect().top && p.querySelector(".cmd")!.getBoundingClientRect().top < p.getBoundingClientRect().top;
  });
  expect(hid).toBe(true);
  await wait(page, 150);
  await page.mouse.click(...xy(await center(choice(page, "allow_once"))));
  expect(await answers(page)).toEqual([]);
  expect(await reasons(page)).toContain("hidden");
  await plate(page).evaluate((p) => { p.scrollTop = 0; });
  await wait(page, 150);
  await page.mouse.click(...xy(await center(choice(page, "allow_once"))));
  expect(await answers(page)).toEqual(["allow_once"]);
});

test("in a window in the background the answers look inactive and a click answers nothing", { tag: ["@background"] }, async ({ page }) => {
  await open(page);
  const { shownAt } = await ask(page);
  await settle(page, shownAt);
  await page.evaluate(() => window.dispatchEvent(new FocusEvent("blur")));
  expect(await page.evaluate(() => document.documentElement.dataset.active)).toBe("0");
  await page.mouse.click(...xy(await center(choice(page, "allow_once"))));
  expect(await answers(page)).toEqual([]);
  expect(await reasons(page)).toContain("background");
  await page.evaluate(() => window.dispatchEvent(new FocusEvent("focus")));
  await wait(page, 150);
  await page.mouse.click(...xy(await center(choice(page, "allow_once"))));
  expect(await answers(page)).toEqual(["allow_once"]);
});

test("a question that arrives while you type takes no focus, and your Return stays in the draft", async ({ page }) => {
  await open(page);
  const field = page.locator(".compose textarea");
  await field.click();
  await page.keyboard.type("Look at");
  const id = await page.evaluate(() => window.__sample!.ask());
  await page.keyboard.type(" the backoff");
  await page.keyboard.press("Enter");
  await page.keyboard.type("too");
  await expect(plate(page)).toHaveAttribute("data-request", id);
  expect(await focused(page)).toMatch(/^TEXTAREA/);
  expect(await field.inputValue()).toBe("Look at the backoff\ntoo");
  expect(await answers(page)).toEqual([]);
});

test("a second blur before the focus frame leaves the window inactive", { tag: ["@background"] }, async ({ page }) => {
  await open(page);
  const { shownAt } = await ask(page);
  await settle(page, shownAt);
  await page.evaluate(() => {
    for (const event of ["blur", "focus", "blur"]) window.dispatchEvent(new FocusEvent(event));
  });
  await wait(page, 150);
  await page.mouse.click(...xy(await center(choice(page, "allow_once"))));
  expect(await answers(page)).toEqual([]);
  expect(await reasons(page)).toContain("background");
});

test("a refused pointer leaves the next assistive click usable", { tag: ["@activation", "@button"] }, async ({ page }) => {
  await open(page);
  const { shownAt } = await ask(page);
  await settle(page, shownAt);
  const { x, y } = await center(choice(page, "allow_once"));
  await page.mouse.click(x, y, { button: "right" });
  await wait(page, 100);
  expect(await answers(page)).toEqual([]);
  await click(page);
  expect(await answers(page)).toEqual(["allow_once"]);
});

test("a delayed mouse click cannot act as an assistive click", { tag: ["@sequence"] }, async ({ page }) => {
  await open(page);
  const { shownAt } = await ask(page);
  await settle(page, shownAt);
  await choice(page, "allow_once").evaluate((b) => {
    b.dispatchEvent(new MouseEvent("click", { bubbles: true, cancelable: true, detail: 1 }));
  });
  expect(await answers(page)).toEqual([]);
});

test("a cancelled touch does not swallow a later assistive click", { tag: ["@activation"] }, async ({ page }) => {
  await open(page);
  const { shownAt } = await ask(page);
  await settle(page, shownAt);
  await choice(page, "allow_once").evaluate((b) => {
    const box = b.getBoundingClientRect();
    for (const type of ["pointerdown", "pointercancel"]) {
      b.dispatchEvent(new PointerEvent(type, {
        pointerId: 3, pointerType: "touch", bubbles: true, cancelable: true,
        clientX: box.left + box.width / 2, clientY: box.top + box.height / 2,
      }));
    }
  });
  await wait(page, 100);
  expect(await answers(page)).toEqual([]);
  await click(page);
  expect(await answers(page)).toEqual(["allow_once"]);
});
