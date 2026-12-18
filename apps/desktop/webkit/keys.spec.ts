import { expect, test, type Page } from "@playwright/test";
import { answers, ask, center, choice, focused, now, open, plate, reasons, settle, until } from "./guard";

// Return and Space, from the real keyboard. Each test is tagged with the
// rules it holds: with exactly one of them switched off, it must fail.

test.use({ reducedMotion: "reduce" });

/** Goes to the question with Command-J, then tabs to the choice. */
async function tabTo(page: Page, id: string): Promise<void> {
  await page.keyboard.press("Meta+j");
  for (let i = 0; i < 8 && (await focused(page)) !== `BUTTON.btn${id}`; i++) await page.keyboard.press("Tab");
  expect(await focused(page)).toBe(`BUTTON.btn${id}`);
}

async function ready(page: Page, query: Record<string, string> = {}): Promise<string> {
  await open(page, query);
  const { id, shownAt } = await ask(page);
  await settle(page, shownAt);
  return id;
}

const wait = async (page: Page, ms: number) => until(page, (await now(page)) + ms);

const modified: [string, (page: Page) => Promise<void>][] = [
  ["Shift-Return", (page) => page.keyboard.press("Shift+Enter")],
  ["Option-Space", (page) => page.keyboard.press("Alt+Space")],
  ["Control-Return", (page) => page.keyboard.press("Control+Enter")],
  // Command pressed before the release, and let go after it. Held twice over:
  // the modifier at the release, and a modifier pressed while Return is down.
  ["Return with Command at its release", async (page) => {
    await page.keyboard.down("Enter");
    await page.keyboard.down("Meta");
    await page.keyboard.up("Enter");
    await page.keyboard.up("Meta");
  }],
];
for (const [what, act] of modified) {
  const twice = what.includes("release");
  test(`${what} on Allow presses nothing`, { tag: twice ? [] : ["@modifier"] }, async ({ page }) => {
    await ready(page);
    await tabTo(page, "allow_once");
    await act(page);
    expect(await answers(page)).toEqual([]);
    expect(await reasons(page)).toContainEqual(twice ? expect.stringMatching(/^(key|modifier)$/) : "modifier");
    await page.keyboard.press("Enter");
    expect(await answers(page)).toEqual(["allow_once"]);
  });
}

test("Command-Return never answers, on the question or with a draft", { tag: ["@modifier"] }, async ({ page }) => {
  await ready(page, { approving: "allow_once" });
  await page.locator(".compose textarea").click();
  await page.keyboard.type("Run them");
  await page.keyboard.press("Meta+Enter");
  await page.keyboard.press("Meta+j");
  await page.keyboard.press("Meta+Enter");
  expect(await answers(page)).toEqual([]);
  await page.keyboard.press("Enter");
  expect(await answers(page)).toEqual(["allow_once"]);
});

async function compose(page: Page, el: string, type: "compositionstart" | "compositionend"): Promise<void> {
  await page.locator(el).evaluate((n, t) => { n.dispatchEvent(new CompositionEvent(t, { bubbles: true, data: "日本" })); }, type);
}
const composed: [string, (page: Page) => Promise<void>][] = [
  ["in the draft", async (page) => {
    await page.locator(".compose textarea").click();
    await compose(page, ".compose textarea", "compositionstart");
    await page.keyboard.press("Enter");
    await compose(page, ".compose textarea", "compositionend");
    await tabTo(page, "allow_once");
  }],
  ["on a focused button", async (page) => {
    await tabTo(page, "allow_once");
    await compose(page, '[data-choice="allow_once"]', "compositionstart");
    await page.keyboard.press("Enter");
    await compose(page, '[data-choice="allow_once"]', "compositionend");
  }],
  // The confirming key as the browser marks it.
  ["marked as composing by the browser", async (page) => {
    await tabTo(page, "allow_once");
    await choice(page, "allow_once").evaluate((b) => {
      for (const t of ["keydown", "keyup"]) b.dispatchEvent(new KeyboardEvent(t, { key: "Enter", isComposing: true, bubbles: true }));
    });
  }],
];
for (const [where, act] of composed) {
  test(`Return while an input method composes, ${where}, answers nothing`, { tag: where === "in the draft" ? [] : ["@composing"] }, async ({ page }) => {
    await ready(page);
    await act(page);
    expect(await answers(page)).toEqual([]);
    if (where !== "in the draft") expect(await reasons(page)).toContain("composing");
    await page.keyboard.press("Enter");
    expect(await answers(page)).toEqual(["allow_once"]);
  });
}

test("a key held down so that it repeats answers nothing", { tag: ["@repeat"] }, async ({ page }) => {
  await ready(page);
  await tabTo(page, "allow_once");
  await page.keyboard.down("Enter");
  await wait(page, 100);
  await page.keyboard.down("Enter");
  await wait(page, 100);
  await page.keyboard.up("Enter");
  expect(await answers(page)).toEqual([]);
  expect(await reasons(page)).toContain("repeat");
  await page.keyboard.press("Enter");
  expect(await answers(page)).toEqual(["allow_once"]);
});

test("a key acts on its release within 550 ms: held for a second, it answers nothing", { tag: ["@release"] }, async ({ page }) => {
  await ready(page);
  await tabTo(page, "allow_once");
  await page.keyboard.down("Enter");
  await wait(page, 700);
  await page.keyboard.up("Enter");
  // Held for a second, repeating as a held key does.
  await page.keyboard.down("Enter");
  for (let i = 0; i < 5; i++) { await wait(page, 200); await page.keyboard.down("Enter"); }
  await page.keyboard.up("Enter");
  expect(await answers(page)).toEqual([]);
  expect(await reasons(page)).toContain("late");
  await page.keyboard.press("Enter");
  expect(await answers(page)).toEqual(["allow_once"]);
});

test("Return and Space on a focused button belong to it: on Deny they deny", { tag: ["@focused"] }, async ({ page }) => {
  await ready(page, { approving: "allow_once" });
  await tabTo(page, "deny");
  await page.keyboard.press("Enter");
  expect(await answers(page)).toEqual(["deny"]);
  await page.evaluate(() => window.__sample!.close("guard-q1"));
  const { shownAt } = await ask(page, { question: "Run the queue tests again?" });
  await settle(page, shownAt);
  await tabTo(page, "deny");
  await page.keyboard.press("Space");
  expect(await answers(page)).toEqual(["deny", "deny"]);
});

test("a click on the question gives it the focus but never arms Return; Command-J does", { tag: ["@armed"] }, async ({ page }) => {
  await ready(page, { approving: "allow_once" });
  await page.mouse.click(...xy(await center(plate(page).locator("h2"))));
  expect(await focused(page)).toMatch(/^SECTION\.plate/);
  await page.keyboard.press("Enter");
  expect(await answers(page)).toEqual([]);
  expect(await reasons(page)).toContain("unarmed");
  await page.keyboard.press("Meta+j");
  await page.keyboard.press("Enter");
  expect(await answers(page)).toEqual(["allow_once"]);
});

const interrupted: [string, (page: Page) => Promise<void>][] = [
  ["the focus leaving and coming back", async (page) => {
    await page.locator(".compose textarea").focus();
    await choice(page, "allow_once").focus();
  }],
  ["a modifier coming and going", async (page) => {
    await page.keyboard.down("Shift");
    await page.keyboard.up("Shift");
  }],
  ["the window going to the background and back", async (page) => {
    await page.evaluate(() => { window.dispatchEvent(new FocusEvent("blur")); window.dispatchEvent(new FocusEvent("focus")); });
    await wait(page, 100);
  }],
  ["an input method starting", (page) => compose(page, '[data-choice="allow_once"]', "compositionstart").then(() => compose(page, '[data-choice="allow_once"]', "compositionend"))],
];
for (const [what, act] of interrupted) {
  test(`a held Return dies on ${what}`, { tag: ["@between"] }, async ({ page }) => {
    await ready(page);
    await tabTo(page, "allow_once");
    await page.keyboard.down("Enter");
    await act(page);
    await page.keyboard.up("Enter");
    expect(await answers(page)).toEqual([]);
    await page.keyboard.press("Enter");
    expect(await answers(page)).toEqual(["allow_once"]);
  });
}

test("a stream switched under a held key brings the same question back as a new one", { tag: ["@restart"] }, async ({ page }) => {
  await ready(page);
  await tabTo(page, "allow_once");
  await page.keyboard.down("Enter");
  await page.evaluate(() => window.__sample!.reconnect());
  await page.waitForFunction(() => (window.__guardLog ?? []).filter((e) => e.type === "shown").length > 1);
  await choice(page, "allow_once").focus();
  await page.keyboard.up("Enter");
  expect(await answers(page)).toEqual([]);
});

test("Command-J goes to the question and answers nothing; Return there presses nothing no choice is named for", async ({ page }) => {
  await ready(page);
  await page.keyboard.press("Meta+j");
  expect(await focused(page)).toMatch(/^SECTION\.plate/);
  await page.keyboard.press("Enter");
  await page.keyboard.press("Space");
  expect(await answers(page)).toEqual([]);
  expect(await reasons(page)).toContain("no-default");
});

test("Escape never answers, on the question or on a choice", async ({ page }) => {
  await ready(page, { approving: "allow_once" });
  await page.keyboard.press("Meta+j");
  await page.keyboard.press("Escape");
  await tabTo(page, "deny");
  await page.keyboard.press("Escape");
  expect(await answers(page)).toEqual([]);
});

const xy = (p: { x: number; y: number }): [number, number] => [p.x, p.y];
