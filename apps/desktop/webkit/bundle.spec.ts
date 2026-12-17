import { readdirSync, readFileSync } from "node:fs";
import { expect, test } from "@playwright/test";

// The app build has no stand-in answers, no record of the guard and no
// switch for its rules; the sample build has all three, so the check
// cannot pass by reading the wrong files.

// The query names, the record, the buttons and the sample's driver. The rule
// set itself is in both builds; in the app build it is always empty.
const MARKS = ["unguard", "__guardLog", "data-stand-in", "togo:stand-in", "__sample"];

function built(dir: string): string {
  const assets = `${dir}/assets`;
  const files = readdirSync(assets).filter((f) => f.endsWith(".js") || f.endsWith(".css")).map((f) => readFileSync(`${assets}/${f}`, "utf8"));
  return [readFileSync(`${dir}/index.html`, "utf8"), ...files].join("\n");
}

test("the app build holds no stand-in answers and no switch for the guard", () => {
  const app = built("dist");
  const sample = built("dist-sample");
  for (const m of MARKS) {
    expect(sample, `the sample build has ${m}`).toContain(m);
    expect(app, `the app build has no ${m}`).not.toContain(m);
  }
  // The guard itself is in both.
  expect(app).toContain("[data-choice]");
});
