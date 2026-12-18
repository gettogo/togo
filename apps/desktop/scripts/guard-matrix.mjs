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

// A test that could not act at the moment it meant to says so (LATE in
// webkit/guard.ts) and proves nothing either way. Only those are run again.
const LATE = "too slow to act on time";
const AGAIN = 3;

function once(rule, only, name) {
  const report = join(scratch, `${rule || "whole"}-${name}.json`);
  const env = { ...process.env, UNGUARD: rule, GUARD_REPORT: report };
  spawnSync("pnpm", ["exec", "playwright", "test", ...only], { env, stdio: ["ignore", "ignore", "inherit"] });
  const tests = [];
  const walk = (suite) => {
    for (const spec of suite.specs ?? []) {
      const errors = spec.tests.flatMap((t) => t.results.flatMap((r) => r.errors ?? [])).map((e) => String(e.message ?? "").replace(/\x1b\[[0-9;]*m/g, ""));
      tests.push({
        title: `${spec.file} › ${spec.title}`,
        at: `${join("webkit", spec.file)}:${spec.line}`,
        tags: spec.tags.map((t) => t.replace(/^@/, "")),
        ok: spec.ok,
        late: !spec.ok && errors.some((m) => m.includes(LATE)),
        why: (errors[0] ?? "").split("\n").slice(0, 4).join(" ").replace(/\s+/g, " ").slice(0, 300),
      });
    }
    for (const s of suite.suites ?? []) walk(s);
  };
  for (const s of JSON.parse(readFileSync(report, "utf8")).suites) walk(s);
  return tests;
}

function run(rule) {
  const tests = once(rule, [], "0");
  for (let n = 1; n <= AGAIN && tests.some((t) => t.late); n++) {
    const again = once(rule, [...new Set(tests.filter((t) => t.late).map((t) => t.at))], String(n));
    for (const t of again) {
      const i = tests.findIndex((x) => x.title === t.title && x.late);
      if (i >= 0) tests[i] = t;
    }
  }
  for (const t of tests.filter((t) => t.late)) { wrong++; console.log(`${rule || "every rule on"}: the machine was too slow to tell, ${AGAIN + 1} times: ${t.title}`); }
  return tests.filter((t) => !t.late);
}

let wrong = 0;
const asked = process.argv.slice(2);
let tagged = null;
if (!asked.length) {
  const whole = run("");
  for (const t of whole.filter((t) => !t.ok)) { wrong++; console.log(`fails with every rule on: ${t.title}: ${t.why}`); }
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
  for (const t of extra) console.log(`${rule}: fails though it is not tagged with it: ${t}: ${results.find((r) => r.title === t).why}`);
  wrong += missing.length + extra.length;
  if (!missing.length && !extra.length) console.log(`${rule}: red without it: ${expected.length} of ${results.length} tests, as tagged`);
}
rmSync(scratch, { recursive: true, force: true });
process.exit(wrong ? 1 : 0);
