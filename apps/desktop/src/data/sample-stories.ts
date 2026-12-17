// Hand-written jobs for the sample, part one. Invented projects, names and
// output. Times are minutes before the sample starts.

import type { HarnessFileChange, HarnessItemNotice, HarnessItemTool, HarnessQuestion } from "../seam/harness";
import type { Request, RunPhase } from "../seam/records";

export type Tool = {
  name: string, title: string, category: HarnessItemTool["category"],
  command?: string, file?: string, output?: string, exit?: number | null,
  files?: HarnessFileChange[], running?: boolean,
}

export type Stop = { id?: string } & (
  | { user: string }
  | { say: string }
  | { tool: Tool }
  // A message that asks; the story's request hangs on it.
  | { ask: string }
  // A form the agent asks; its request carries only the first question, as
  // a helper sends it to a window that does not take whole forms.
  | { form: HarnessQuestion[] }
  | { notice: HarnessItemNotice }
  // Text read by reference, for very long output.
  | { long: string }
  // Assistant text that is still being written.
  | { stream: true }
)

export type Story = {
  id: string, project: number, agent: string, title: string,
  // When the run began, in minutes before the start, and how long it ran;
  // null while it still runs.
  began: number, ran: number | null,
  phase: RunPhase, reason?: string,
  availability?: "online" | "offline",
  request?: Partial<Request>,
  stops: Stop[],
}

export const INVOICE_COMMAND =
  "pnpm vitest run src/billing/invoices src/billing/pdf src/billing/tax --reporter=verbose " +
  "--coverage --coverage.reporter=text --coverage.include='src/billing/**' " +
  "--testNamePattern 'round(s|ing)? (totals|lines|amounts)' --pool=forks --sequence.shuffle=false --bail=1"

export const INVOICE_RESULT = [
  " ✓ src/billing/invoices/total.test.ts (18 tests) 41ms",
  " ✓ src/billing/invoices/rounding.test.ts (22 tests) 37ms",
  " ✓ src/billing/pdf/format.test.ts (14 tests) 29ms",
  " ✓ src/billing/tax/lines.test.ts (10 tests) 22ms",
  "",
  " Test Files  4 passed (4)",
  "      Tests  64 passed (64)",
  "   Duration  1.84s",
  "",
  " % Coverage report from v8",
  " src/billing/money.ts      | 100 |  100 | 100 | 100 |",
  " src/billing/invoices      | 97.4 | 94.1 | 100 | 97.4 |",
].join("\n")

export const STREAM_TEXT =
  "The export spends most of its time in the second pass. Since 7d02f18 each row is formatted " +
  "twice: once to measure the column widths and once to write it. With the region column that " +
  "is 1.2 million extra format calls a night. Measuring from the first thousand rows and writing " +
  "in one pass would bring it back to about 20 minutes. The files would stay byte for byte the " +
  "same unless a later row is wider than any of the first thousand. "

export const STORIES_A: Story[] = [
  {
    id: "c01", project: 0, agent: "opencode", title: "Make the invoice totals round the same way everywhere",
    began: 6, ran: null, phase: "waiting",
    request: { question: "Run the invoice tests?", action: { kind: "command", target: "atlas", command: INVOICE_COMMAND } },
    stops: [
      { user: "Invoice totals on the PDF and in the API differ by a cent now and then. Make them round the same way everywhere." },
      { say: "Looking for every place that rounds money." },
      { tool: { name: "grep", title: "Search for rounding in src/billing", category: "search", command: "rg -n \"round|toFixed\" src/billing",
        output: "src/billing/invoices/total.ts:18:  return Math.round(sum * 100) / 100\nsrc/billing/pdf/format.ts:42:  const shown = amount.toFixed(2)\nsrc/billing/tax/lines.ts:27:  return round(line.net * rate, 2, \"half-up\")" } },
      { tool: { name: "read", title: "Read src/billing/pdf/format.ts", category: "read", file: "src/billing/pdf/format.ts",
        output: "40  export function formatAmount(amount: number, currency: string) {\n41    const symbol = symbols[currency] ?? currency\n42    const shown = amount.toFixed(2)\n43    return `${symbol} ${shown}`\n44  }" } },
      { say: "Three places round, three different ways. The API rounds the sum with `Math.round`, the PDF formats with `toFixed`, and tax lines round half-up per line. `toFixed` turns `1.005` into `1.00` because of how floats are stored, which is the missing cent." },
      { tool: { name: "write", title: "Add roundMoney in src/billing/money.ts", category: "write", file: "src/billing/money.ts",
        files: [{ path: "src/billing/money.ts", added: 31, removed: 0 }] } },
      { tool: { name: "edit", title: "Use roundMoney for totals, PDF amounts and tax lines", category: "edit", file: "src/billing",
        files: [
          { path: "src/billing/invoices/total.ts", added: 3, removed: 2 },
          { path: "src/billing/pdf/format.ts", added: 2, removed: 1 },
          { path: "src/billing/tax/lines.ts", added: 2, removed: 2 },
        ] } },
      { tool: { name: "write", title: "Add rounding cases to src/billing/invoices/rounding.test.ts", category: "write", file: "src/billing/invoices/rounding.test.ts",
        files: [{ path: "src/billing/invoices/rounding.test.ts", added: 58, removed: 0 }] } },
      { say: "All three now call `roundMoney`, which works in whole cents and rounds **half-even** for the invoice's currency. I added cases for `1.005`, negative credit notes and the three-decimal currencies. I want to run the billing tests with coverage to make sure nothing else rounded on its own." },
      { ask: "Asks to run the billing tests." },
    ],
  },
  {
    id: "c02", project: 0, agent: "claude", title: "Explain why the nightly export takes twice as long",
    began: 4, ran: null, phase: "running",
    stops: [
      { user: "The nightly export went from 20 to 40 minutes last week. Find out why. Don't change anything yet." },
      { tool: { name: "bash", title: "List recent changes to the export", category: "shell", command: "git log --since='2 weeks ago' --oneline -- src/export",
        output: "a41c9e2 Format currency columns with locale rules\n7d02f18 Measure column widths before writing\n19be6aa Add the region column" } },
      { tool: { name: "read", title: "Read src/export/writer.ts", category: "read", file: "src/export/writer.ts",
        output: "61  for (const row of rows) widths.measure(format(row))\n62  for (const row of rows) out.write(pad(format(row), widths))" } },
      { id: "c02-live", stream: true },
    ],
  },
  {
    id: "c03", project: 0, agent: "codex", title: "Add paging to the customer list",
    began: 190, ran: 11, phase: "completed",
    stops: [
      { user: "The customer list loads all 40,000 rows at once. Add paging." },
      { say: "Plan:\n- cursor paging on `/customers`, 50 per page\n- keep `?offset` working for old links\n- load more on scroll in the list view" },
      { tool: { name: "apply_patch", title: "Page /customers by cursor", category: "edit", file: "src/api/customers.ts",
        files: [{ path: "src/api/customers.ts", added: 38, removed: 6 }, { path: "src/web/customers/List.tsx", added: 21, removed: 9 }] } },
      { tool: { name: "shell", title: "Run the customer tests", category: "shell", command: "pnpm test src/api/customers",
        output: " Test Files  3 passed (3)\n      Tests  31 passed (31)\n   Duration  2.07s", exit: 0 } },
      { say: "Done.\n- `/customers` returns 50 rows and a `next` cursor\n- `?offset` still works and answers with the cursor form\n- the list loads the next page near the bottom" },
    ],
  },
  {
    id: "c04", project: 0, agent: "pi", title: "Rename the settings keys to the new scheme",
    began: 1_570, ran: 6, phase: "completed",
    stops: [
      { user: "Rename the settings keys from snake_case to dotted names. Old files must keep working." },
      { tool: { name: "grep", title: "Find the old keys", category: "search", command: "rg -l \"export_format|retry_limit|page_size\" src",
        output: "src/settings/keys.ts\nsrc/settings/load.ts\nsrc/export/options.ts" } },
      { tool: { name: "edit", title: "Rename keys in src/settings", category: "edit", file: "src/settings/keys.ts",
        files: [{ path: "src/settings/keys.ts", added: 27, removed: 12 }, { path: "src/settings/load.ts", added: 9, removed: 2 }] } },
      { say: "Renamed 9 keys. Old names are read once and saved under the new ones." },
    ],
  },
  {
    id: "c05", project: 0, agent: "omp", title: "Find where the retry counter resets",
    began: 9, ran: null, phase: "running",
    stops: [
      { user: "The retry counter sometimes starts at zero again in the middle of a run. Find where." },
      { tool: { name: "grep", title: "Find where retries are set to zero", category: "search", command: "rg -n \"retries = 0\" src/queue",
        output: "src/queue/claim.ts:22:    job.retries = 0\nsrc/queue/drain.ts:15:  for (const job of jobs) job.retries = 0" } },
      { say: "Two places set it to zero: claiming a job, and `drain()`. `drain()` runs whenever the queue looks empty, and a job waiting out its backoff is *not* in the queue at that moment." },
      { tool: { name: "read", title: "Read src/queue/drain.ts", category: "read", file: "src/queue/drain.ts",
        output: "12  export function drain(jobs: Job[]) {\n13    if (queue.size > 0) return\n14    // start fresh for the next batch\n15    for (const job of jobs) job.retries = 0\n16  }" } },
    ],
  },
  {
    id: "c06", project: 1, agent: "omp", title: "Split the upload handler into smaller steps",
    began: 7, ran: null, phase: "running",
    stops: [
      { user: "upload.ts is 600 lines. Split it into receive, scan, store and notify. No change in behaviour." },
      { say: "I'll split it and run the upload tests with the debug log, so the timings can be compared with the last run. Here is the full log of that run first." },
      { id: "c06-log", long: "" },
      { tool: { name: "edit", title: "Split src/upload/upload.ts into four steps", category: "edit", file: "src/upload",
        files: [
          { path: "src/upload/receive.ts", added: 88, removed: 0 }, { path: "src/upload/scan.ts", added: 64, removed: 0 },
          { path: "src/upload/store.ts", added: 97, removed: 0 }, { path: "src/upload/notify.ts", added: 41, removed: 0 },
          { path: "src/upload/upload.ts", added: 32, removed: 544 },
        ] } },
      { id: "c06-run", tool: { name: "bash", title: "Run the upload tests with the debug log", category: "shell",
        command: "pnpm test:upload --verbose --log-level=debug", running: true } },
    ],
  },
  {
    id: "c07", project: 1, agent: "opencode", title: "Pick a branch for the release notes",
    began: 3, ran: null, phase: "waiting",
    request: {
      question: "Which branch should the release notes go on?", action: { kind: "question", target: "harbor" },
      choices: [{ id: "main", label: "main" }, { id: "next", label: "next" }, { id: "release-2.4", label: "release-2.4" }],
    },
    stops: [
      { user: "Write the release notes for 2.4 and commit them on the right branch." },
      { tool: { name: "bash", title: "List remote branches", category: "shell", command: "git branch -r",
        output: "  origin/main\n  origin/next\n  origin/release-2.4", exit: 0 } },
      { say: "The notes are in docs/releases/2.4.md. Three branches could take them." },
      { ask: "Which branch should the release notes go on?" },
    ],
  },
  {
    id: "c08", project: 1, agent: "pi", title: "Clean up the old feature flags",
    began: 5, ran: null, phase: "waiting",
    request: { question: "Delete the 6 unused flags?", action: { kind: "command", target: "harbor", command: "pnpm flags prune --unused --days=90 --yes" } },
    stops: [
      { user: "Remove feature flags nobody has read in 90 days." },
      { tool: { name: "bash", title: "List unused flags", category: "shell", command: "pnpm flags list --unused --days=90",
        output: "new-uploader      last read 212 days ago\nbeta-search       last read 171 days ago\nlegacy-thumbs     last read 160 days ago\nquick-share       last read 133 days ago\nsoft-delete-v1    last read 120 days ago\nwide-cards        last read 97 days ago", exit: 0 } },
      { ask: "Six flags. Delete them?" },
    ],
  },
  {
    id: "c09", project: 1, agent: "claude", title: "Draft the migration checklist",
    began: 130, ran: 5, phase: "completed",
    stops: [
      { user: "Draft a checklist for moving uploads to the new bucket." },
      { say: "Here is a first version:\n\n1. Freeze new uploads for the move window and show a notice.\n2. Copy objects with checksums; keep a list of failures.\n3. Point reads at the new bucket, writes still at the old one.\n4. Compare counts and sizes per day folder.\n5. Switch writes. Keep the old bucket read-only for a week.\n6. Remove the old bucket after sign-off.\n\nThe longest step is 2, about four hours for 1.3 TB." },
    ],
  },
  {
    id: "c10", project: 1, agent: "codex", title: "Speed up the search index rebuild",
    began: 54, ran: 14, phase: "failed", reason: "Tests failed: 2 of 48 in src/search/rebuild.test.ts",
    stops: [
      { user: "The search index rebuild takes 9 minutes. Make it faster." },
      { say: "Plan:\n- insert in batches of 500\n- build the index after loading, not during" },
      { tool: { name: "apply_patch", title: "Batch inserts in src/search/rebuild.ts", category: "edit", file: "src/search/rebuild.ts",
        files: [{ path: "src/search/rebuild.ts", added: 44, removed: 19 }] } },
      { tool: { name: "shell", title: "Run the search tests", category: "shell", command: "pnpm test src/search", exit: 1,
        output: " FAIL src/search/rebuild.test.ts > keeps deleted documents out\nAssertionError: expected 1204 to be 1198\n\n FAIL src/search/rebuild.test.ts > resumes after a crash\nAssertionError: expected 'building' to be 'ready'\n\n Test Files  1 failed | 5 passed (6)\n      Tests  2 failed | 46 passed (48)" } },
      { notice: { level: "error", code: "error", text: "Run ended: tests failed." } },
      { say: "Stopped. The rebuild is three times faster, but two tests fail:\n- deleted documents come back, because a batch skips the tombstone check\n- resume reads the state flag before the last batch is written\n\nThe first needs a choice. Per batch it would be:\n\n```ts\nconst live = batch.filter((doc) => !tombstones.has(doc.id))\n```\n\nPer row is slower but keeps the order of the log." },
    ],
  },
]
