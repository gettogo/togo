// Shows that every test of the answer guard is red without its rule. The
// WebKit suite runs once whole, where every test must pass, and then once
// with each rule switched off (?unguard=<rule>, sample build only), where
// exactly the tests tagged with that rule must fail and every other test
// must still pass. Expects both builds to exist (see `pnpm webkit:matrix`).
// Names of rules on the command line run only those, without the whole run.

import { spawnSync } from "node:child_process";
import { mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

const scratch = mkdtempSync(join(tmpdir(), "guard-matrix-"));

function run(rule) {
  const report = join(scratch, `${rule || "whole"}.json`);
  const env = { ...process.env, UNGUARD: rule, GUARD_REPORT: report };
  spawnSync("pnpm", ["exec", "playwright", "test"], { env, stdio: ["ignore", "ignore", "inherit"] });
  const tests = [];
  const walk = (suite) => {
    for (const spec of suite.specs ?? []) tests.push({ title: `${spec.file} › ${spec.title}`, tags: spec.tags.map((t) => t.replace(/^@/, "")), ok: spec.ok });
    for (const s of suite.suites ?? []) walk(s);
  };
  for (const s of JSON.parse(readFileSync(report, "utf8")).suites) walk(s);
  return tests;
}

let wrong = 0;
const asked = process.argv.slice(2);
let tagged = null;
if (!asked.length) {
  const whole = run("");
  for (const t of whole.filter((t) => !t.ok)) { wrong++; console.log(`fails with every rule on: ${t.title}`); }
  tagged = [...new Set(whole.flatMap((t) => t.tags))].sort();
}
for (const rule of asked.length ? asked : tagged) {
  const results = run(rule);
  if (!results.some((t) => t.tags.includes(rule))) { wrong++; console.log(`${rule}: no test is tagged with it`); continue; }
  const red = results.filter((t) => !t.ok).map((t) => t.title).sort();
  const expected = results.filter((t) => t.tags.includes(rule)).map((t) => t.title).sort();
  const missing = expected.filter((t) => !red.includes(t));
  const extra = red.filter((t) => !expected.includes(t));
  for (const t of missing) console.log(`${rule}: still passes without its rule: ${t}`);
  for (const t of extra) console.log(`${rule}: fails though it is not tagged with it: ${t}`);
  wrong += missing.length + extra.length;
  if (!missing.length && !extra.length) console.log(`${rule}: red without it: ${expected.length} of ${results.length} tests, as tagged`);
}
rmSync(scratch, { recursive: true, force: true });
process.exit(wrong ? 1 : 0);
