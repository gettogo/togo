// Hand-written jobs for the sample, part two, the passages that make up a
// long history, and the long upload log.

import type { Story } from "./sample-stories";

export const STORIES_B: Story[] = [
  {
    id: "c11", project: 2, agent: "pi", title: "Write tests for the date parser",
    began: 310, ran: 8, phase: "completed",
    stops: [
      { user: "Add tests for parseDate: time zones, leap days, bad input." },
      { tool: { name: "write", title: "Add src/dates/parse.test.ts", category: "write", file: "src/dates/parse.test.ts",
        files: [{ path: "src/dates/parse.test.ts", added: 112, removed: 0 }] } },
      { tool: { name: "bash", title: "Run the date tests", category: "shell", command: "pnpm test src/dates",
        output: " Test Files  1 passed (1)\n      Tests  27 passed (27)", exit: 0 } },
      { say: "27 tests. One found a bug: 2028-02-29T24:00 was accepted. Fixed in parse.ts." },
    ],
  },
  {
    id: "c12", project: 2, agent: "codex", title: "Check the rate limiter under load",
    began: 2_950, ran: 22, phase: "unknown", availability: "offline",
    stops: [
      { user: "Run the load script against the rate limiter and tell me where it breaks." },
      { tool: { name: "shell", title: "Load the limiter at 2,000 requests a second", category: "shell",
        command: "pnpm load:limiter --rps=2000 --duration=60s",
        output: "rps   p50     p99     errors\n500   3 ms    9 ms    0\n1000  4 ms    11 ms   0\n1500  5 ms    12 ms   0\n2000  21 ms   340 ms  0", exit: 0 } },
      { say: "- holds at 1,500 requests a second\n- at 2,000 p99 jumps from 12 ms to 340 ms\n- the lock around the bucket map is the hot spot" },
    ],
  },
  {
    id: "c13", project: 2, agent: "opencode", title: "Tidy the error messages in the form",
    began: 1_480, ran: 9, phase: "stopped",
    stops: [
      { user: "Make the form errors say what to fix, not what went wrong." },
      { tool: { name: "edit", title: "Rewrite messages in src/forms/messages.ts", category: "edit", file: "src/forms/messages.ts",
        files: [{ path: "src/forms/messages.ts", added: 18, removed: 18 }] } },
      { say: "Changed 18 messages. 'Invalid value' is now 'Enter a date like 2026-12-31'." },
      { notice: { level: "info", code: "interrupted", text: "Stopped from the terminal." } },
    ],
  },
  {
    id: "c14", project: 2, agent: "claude", title: "Answer the setup questions",
    began: 2, ran: null, phase: "waiting",
    request: {
      question: "Which port should the database use?",
      action: { kind: "question", target: "ledger" }, choices: [{ id: "5432", label: "5432" }, { id: "5433", label: "5433" }], responseMode: "terminal",
    },
    stops: [
      { user: "Set up the ledger service on this machine." },
      { say: "The setup script asks three questions in one form: the database port, whether to load sample data, and the admin email. That form can only be filled in the terminal." },
      { form: [
        { id: "port", header: "Database", prompt: "Which port should the database use?", options: [{ id: "5432", label: "5432" }, { id: "5433", label: "5433" }], multi: false, allowText: true },
        { id: "sample", header: "Sample data", prompt: "Load the sample data?", options: [{ id: "yes", label: "Yes" }, { id: "no", label: "No" }], multi: false, allowText: false },
        { id: "email", header: "Admin", prompt: "Which email should the admin account use?", options: [], multi: false, allowText: true },
      ] },
    ],
  },
  {
    id: "c15", project: 2, agent: "omp", title: "Update the onboarding copy",
    began: 6, ran: null, phase: "waiting",
    request: {
      question: "What should the welcome screen say to people who skipped setup?",
      action: { kind: "question", target: "ledger" }, choices: [{ id: "reply", label: "Reply", acceptsText: true }],
      responseMode: "message",
    },
    stops: [
      { user: "Rewrite the onboarding screens. Keep every screen to two sentences." },
      { tool: { name: "edit", title: "Rewrite src/onboarding/copy.ts", category: "edit", file: "src/onboarding/copy.ts",
        files: [{ path: "src/onboarding/copy.ts", added: 24, removed: 31 }] } },
      { say: "Four of five screens are done. The last one greets people who skipped setup, and I don't know what it should promise them." },
      { ask: "What should the welcome screen say to people who skipped setup?" },
    ],
  },
  {
    id: "c16", project: 3, agent: "opencode", title: "Sort the map markers by distance",
    began: 4_400, ran: 7, phase: "completed",
    stops: [
      { user: "Sort the side list by distance from the map center." },
      { tool: { name: "edit", title: "Sort markers in src/map/markers.ts", category: "edit", file: "src/map/markers.ts",
        files: [{ path: "src/map/markers.ts", added: 15, removed: 4 }] } },
      { say: "Sorted by great-circle distance from the center. It re-sorts when panning ends, not on every frame." },
    ],
  },
  {
    id: "c17", project: 3, agent: "pi", title: "Cache the weather tiles",
    began: 1_830, ran: 5, phase: "completed",
    stops: [
      { user: "Cache weather tiles for ten minutes." },
      { tool: { name: "write", title: "Add src/tiles/cache.ts", category: "write", file: "src/tiles/cache.ts",
        files: [{ path: "src/tiles/cache.ts", added: 33, removed: 0 }] } },
      { say: "Cached for ten minutes, keyed by zoom, x, y and the hour." },
    ],
  },
  {
    id: "c18", project: 3, agent: "claude", title: "Fix the dark mode contrast in charts",
    began: 250, ran: 6, phase: "completed",
    stops: [
      { user: "Chart labels are hard to read in dark mode." },
      { tool: { name: "read", title: "Read src/charts/theme.ts", category: "read", file: "src/charts/theme.ts",
        output: "14  dark: {\n15    label: \"#6b7280\",\n16    grid: \"#1f2937\",\n17    background: \"#111827\",\n18  }" } },
      { tool: { name: "edit", title: "Raise label contrast in src/charts/theme.ts", category: "edit", file: "src/charts/theme.ts",
        files: [{ path: "src/charts/theme.ts", added: 9, removed: 9 }] } },
      { say: "The labels were #6b7280 on #111827, a contrast of 3.9 to 1. They are #9ca3af now, 7.1 to 1. Grid lines stay dim so the labels stand out." },
    ],
  },
  {
    id: "c19", project: 3, agent: "codex", title: "Port the CSV import to streams",
    began: 2_890, ran: 18, phase: "completed",
    stops: [
      { user: "The CSV import reads the whole file into memory. Stream it." },
      { tool: { name: "apply_patch", title: "Stream rows in src/import/csv.ts", category: "edit", file: "src/import/csv.ts",
        files: [{ path: "src/import/csv.ts", added: 61, removed: 40 }] } },
      { tool: { name: "shell", title: "Run the import tests", category: "shell", command: "pnpm test src/import",
        output: " Test Files  2 passed (2)\n      Tests  19 passed (19)", exit: 0 } },
      { say: "- reads in 64 KB chunks\n- a 1 GB file now peaks at 80 MB\n- row errors name their line number again" },
    ],
  },
  {
    id: "c20", project: 3, agent: "omp", title: "Reduce the bundle size of the editor",
    began: 430, ran: 12, phase: "failed", reason: "Build failed: Toolbar is not exported by src/editor/core.ts",
    stops: [
      { user: "The editor bundle is 1.8 MB. Get it under 1 MB." },
      { tool: { name: "edit", title: "Load the toolbar on demand", category: "edit", file: "src/editor",
        files: [{ path: "src/editor/index.ts", added: 12, removed: 30 }, { path: "src/editor/toolbar/load.ts", added: 22, removed: 0 }] } },
      { tool: { name: "bash", title: "Build the editor", category: "shell", command: "pnpm build --filter editor", exit: 1,
        output: "error: \"Toolbar\" is not exported by \"src/editor/core.ts\", imported by \"src/editor/index.ts\".\nBuild failed in 4.2s" } },
      { say: "The build fails because index.ts still imports Toolbar from core after I moved it. The toolbar plugins import it from core too, so I stopped to check which entry they should use before changing them." },
    ],
  },
  {
    id: "c21", project: 3, agent: "opencode", title: "Add keyboard shortcuts to the list view",
    began: 545, ran: 6, phase: "completed",
    stops: [
      { user: "Add j and k to move and Enter to open in the list view." },
      { tool: { name: "edit", title: "Add shortcuts in src/list/keys.ts", category: "edit", file: "src/list/keys.ts",
        files: [{ path: "src/list/keys.ts", added: 29, removed: 0 }] } },
      { say: "j and k move, Enter opens, Escape goes back. They are off while a text field has focus." },
    ],
  },
]

// Earlier sessions on the queue, repeated to make a long history.
export const PASSAGES: [user: string, agent: string][] = [
  ["Why does the worker log 'lease lost' twice?", "The lease is renewed and released in the same tick. The second line is the release, and it is harmless."],
  ["Can jobs run out of order?", "Only across queues. Within one queue they start in order, but a retry can finish after a later job."],
  ["What is the backoff now?", "Doubling from 2 seconds, capped at 5 minutes, with up to 10% jitter."],
  ["Where do failed jobs go?", "After the last retry they move to the dead queue, which keeps them for 14 days."],
  ["Is the dead queue ever replayed on its own?", "No. Only the replay command moves jobs back, and it asks for a queue name."],
  ["How many workers run in production?", "Eight per region. Each takes up to four jobs at once."],
  ["Why did the batch from Tuesday take an hour?", "Three jobs waited on a lock held by a stuck export. The lock timed out after 50 minutes."],
  ["Does a restart lose jobs?", "No. Claimed jobs go back to the queue when their lease expires, after at most 30 seconds."],
]

const STEPS = ["receive", "scan", "store", "notify"] as const

// The full debug log of an upload test run: about 600 lines.
export function uploadLog(): string {
  const lines = ["upload test run, 150 files, debug log", ""]
  for (let f = 1; f <= 150; f++) {
    const name = `fixture-${String(f).padStart(3, "0")}.${["png", "pdf", "csv"][f % 3]}`
    STEPS.forEach((step, i) => {
      const ms = 3 + ((f * 7 + i * 13) % 40)
      lines.push(`+${(f * 0.31 + i * 0.05).toFixed(2)}s  ${step.padEnd(7)} ${name}  ${ms} ms  ok`)
    })
  }
  lines.push("", "150 files, 0 failed, 41.6s")
  return lines.join("\n")
}

// The last part of that log as the tool shows it, under 4 KiB.
export function uploadTail(): string {
  const all = uploadLog().split("\n")
  return all.slice(-60).join("\n")
}
