import { expect, test } from "@playwright/test";
import { answers, ask, open, settle, shown } from "./guard";

// These tests exercise the form after arrival. Match the stationary
// keyboard and pointer tests even when a runner delivers frames slowly.
test.use({ reducedMotion: "reduce" });

// c02 is Claude Code. The default job, c05, is OMP and only takes a fixed choice.
const action = { kind: "question", target: "atlas" };
const form = { questions: [
  { id: "q1", prompt: "Which machines?", options: [
    { id: "mac", label: "Mac", detail: "Runs locally" },
    { id: "linux", label: "Linux" },
  ], default: ["mac"], multi: true, allowText: false },
  { id: "q2", prompt: "Which distribution?", options: [], multi: false, allowText: true,
    when: { question: "q1", equals: ["linux"] } },
] };

test("a whole reply waits for the active fields and a deliberate submit", async ({ page }) => {
  await open(page, { open: "c02" });
  const { shownAt } = await ask(page, { question: "Choose test machines", action, form });
  await settle(page, shownAt, 1250);
  const send = page.getByRole("button", { name: "Send answer" });
  await expect(page.getByRole("checkbox", { name: /Mac/ })).toBeChecked();
  await expect(page.getByText("Runs locally")).toBeVisible();
  await expect(send).toBeEnabled();
  await page.getByLabel("Linux").check();
  await expect(send).toBeDisabled();
  const input = page.getByLabel("Your answer");
  await input.fill("Fedora");
  await input.press("Enter");
  expect(await answers(page)).toEqual([]);
  await expect(send).toBeEnabled();
  await page.waitForTimeout(180);
  await page.getByLabel("Linux").uncheck();
  await expect(input).toHaveCount(0);
  await page.waitForTimeout(180);
  await page.getByLabel("Linux").check();
  await expect(input).toHaveValue("Fedora\n");
  await expect(send).toBeEnabled();
  await send.focus();
  await page.waitForTimeout(150);
  await send.press("Enter");
  expect(await answers(page)).toEqual(["form"]);
});

test("a revision between pressing Send and releasing it cannot submit either draft", { tag: ["@restart"] }, async ({ page }) => {
  await open(page, { open: "c02" });
  const { id, shownAt } = await ask(page, {
    question: "Which branch?", action, choices: [{ id: "other", label: "Branch name", acceptsText: true }],
  });
  await settle(page, shownAt, 1250);
  const input = page.getByLabel("Branch name");
  await input.fill("candidate");
  const send = page.getByRole("button", { name: "Send answer" });
  await send.hover();
  await page.waitForTimeout(150);
  await page.mouse.down();
  expect(await page.evaluate(() => window.__guardLog?.at(-1))).toMatchObject({ phase: "down", outcome: { kind: "held" } });
  await page.evaluate((id) => window.__sample!.revise(id, { question: "Which release?" }), id);
  await settle(page, await shown(page, id, shownAt));
  await page.mouse.up();
  expect(await answers(page)).toEqual([]);
  await expect(input).toHaveValue("");
  await expect(send).toBeDisabled();
  await input.fill("next");
  await page.waitForTimeout(150);
  await send.click();
  expect(await answers(page)).toEqual(["other"]);
});

test("a typed choice after a long list keeps the question visible", async ({ page }) => {
  await open(page, { open: "c02" });
  const choices = Array.from({ length: 32 }, (_, i) => ({ id: String(i), label: "Release " + i }));
  const { shownAt } = await ask(page, {
    question: "Which release?", action, choices: [...choices, { id: "other", label: "Different release", acceptsText: true }],
  });
  await settle(page, shownAt, 1250);
  await page.getByLabel("Different release").fill("nightly");
  const send = page.getByRole("button", { name: "Send answer" });
  await send.scrollIntoViewIfNeeded();
  await page.waitForTimeout(200);
  await send.click();
  expect(await answers(page)).toEqual(["other"]);
});

test("a long command can be inspected and answered with its first line back in view", { tag: ["@evidence"] }, async ({ page }) => {
  await open(page);
  const { shownAt } = await ask(page, {
    action: { kind: "command", target: "atlas", command: "echo line\n".repeat(80) },
  });
  await settle(page, shownAt, 1250);
  const text = page.locator(".plate .cmd pre").first();
  const deny = page.locator(".plate [data-choice='deny']").first();
  await text.evaluate((x) => { x.scrollTop = x.scrollHeight; });
  await deny.scrollIntoViewIfNeeded();
  await page.waitForTimeout(150);
  await deny.click();
  expect(await answers(page)).toEqual([]);
  await text.evaluate((x) => { x.scrollTop = 0; });
  await page.waitForTimeout(150);
  await deny.click();
  expect(await answers(page)).toEqual(["deny"]);
});

test("an older OMP form requires one choice and has no Other field", async ({ page }) => {
  await open(page);
  const { shownAt } = await ask(page, {
    question: "Which color?", action, form: { questions: [{
      id: "color", prompt: "Which color?", allowText: true, required: false, multi: false,
      options: [{ id: "r", label: "Red" }, { id: "g", label: "Green" }],
    }] },
  });
  await settle(page, shownAt, 1250);
  const send = page.getByRole("button", { name: "Send answer" });
  await expect(page.locator(".plate textarea")).toHaveCount(0);
  await expect(send).toBeDisabled();
  await page.getByLabel("Green").check();
  await expect(send).toBeEnabled();
  await send.focus();
  await page.waitForTimeout(150);
  await send.press("Enter");
  expect(await answers(page)).toEqual(["form"]);
});
