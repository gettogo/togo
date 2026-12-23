import { expect, test } from "@playwright/test";
import { open } from "./guard";

test("clicking Find twice closes the empty field without losing the window", async ({ page }) => {
  await open(page);
  const find = page.getByRole("button", { name: "Find a job" });
  await find.click();
  await expect(page.getByRole("searchbox")).toBeFocused();
  await find.click();
  await expect(find).toHaveAttribute("aria-pressed", "false");
  await expect(page.getByRole("searchbox")).toHaveCount(0);
  await expect(page.locator(".compose textarea")).toBeVisible();
});

test("reopening Find while it closes uses the live field", async ({ page }) => {
  await open(page);
  const find = page.getByRole("button", { name: "Find a job" });
  await find.click();
  const field = page.getByRole("searchbox");
  await expect(field).toBeFocused();
  await field.press("Escape");
  await page.keyboard.press("Meta+f");
  await expect(field).toBeFocused();
  await field.fill("no job has this exact name");
  await find.click();
  await expect(find).toHaveAttribute("aria-pressed", "false");
  await find.click();
  await expect(field).toHaveValue("");
});
