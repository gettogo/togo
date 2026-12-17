// Invented content for the sample port: four projects, twenty-one jobs.
// Deterministic, so a view looks the same on every run.

import type { HarnessItem } from "../seam/harness";
import type { Conversation, Message, Request, Row, Run } from "../seam/records";
import type { Local } from "../seam/types";

export const START = Date.parse("2026-12-16T09:00:00Z")
export const at = (ms: number): string => new Date(START + ms).toISOString().replace(".000Z", "Z")

export const PROJECTS = [
  { id: "p-atlas", name: "atlas" },
  { id: "p-harbor", name: "harbor" },
  { id: "p-ledger", name: "ledger" },
  { id: "p-meadow", name: "meadow" },
] as const

export type Role =
  | "approval" | "streaming" | "completed" | "failed" | "stopped" | "offline" | "history"
  | "tool" | "answered" | "vanishes" | "draft" | "idle" | "terminal"

type Spec = [id: string, project: number, agent: string, title: string, role: Role]

export const JOBS: Spec[] = [
  ["c01", 0, "opencode", "Make the invoice totals round the same way everywhere", "approval"],
  ["c02", 0, "claude", "Explain why the nightly export takes twice as long", "streaming"],
  ["c03", 0, "codex", "Add paging to the customer list", "completed"],
  ["c04", 0, "pi", "Rename the settings keys to the new scheme", "completed"],
  ["c05", 0, "omp", "Find where the retry counter resets", "history"],
  ["c06", 1, "omp", "Split the upload handler into smaller steps", "tool"],
  ["c07", 1, "opencode", "Pick a branch for the release notes", "answered"],
  ["c08", 1, "pi", "Clean up the old feature flags", "vanishes"],
  ["c09", 1, "claude", "Draft the migration checklist", "draft"],
  ["c10", 1, "codex", "Speed up the search index rebuild", "failed"],
  ["c11", 2, "pi", "Write tests for the date parser", "completed"],
  ["c12", 2, "codex", "Check the rate limiter under load", "offline"],
  ["c13", 2, "opencode", "Tidy the error messages in the form", "stopped"],
  ["c14", 2, "claude", "Answer the setup questions", "terminal"],
  ["c15", 2, "omp", "Update the onboarding copy", "idle"],
  ["c16", 3, "opencode", "Sort the map markers by distance", "completed"],
  ["c17", 3, "pi", "Cache the weather tiles", "completed"],
  ["c18", 3, "claude", "Fix the dark mode contrast in charts", "idle"],
  ["c19", 3, "codex", "Port the CSV import to streams", "completed"],
  ["c20", 3, "omp", "Reduce the bundle size of the editor", "failed"],
  ["c21", 3, "opencode", "Add keyboard shortcuts to the list view", "idle"],
]

export const LONG_COMMAND =
  "pnpm vitest run src/billing/invoices --reporter=verbose --coverage --coverage.reporter=text " +
  "--coverage.include='src/billing/**' --testNamePattern 'rounds (half-even|half-up) totals across " +
  "currencies with three decimal places and mixed tax rules' --pool=forks --poolOptions.forks.singleFork " +
  "--sequence.shuffle=false --bail=1 -- --locale=en --timezone=UTC"

export const STREAM_TEXT =
  "The export spends most of its time in the second pass. Each row is formatted twice: once to " +
  "measure the column widths and once to write it. Measuring from the first thousand rows and " +
  "writing in one pass would halve the time. The order of the columns would not change, and the " +
  "files would stay byte for byte the same for anything under the sampled widths. "

// A deterministic stream of numbers for filler text.
function seeded(seed: number): () => number {
  let a = seed >>> 0
  return () => {
    a = (a + 0x6d2b79f5) >>> 0
    let t = a
    t = Math.imul(t ^ (t >>> 15), t | 1)
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61)
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296
  }
}

const WORDS = ("the list now reads the setting once and keeps it so later calls do not wait " +
  "on the file which also means a change needs a restart that is noted in the help text").split(" ")

export function filler(seed: number, words: number): string {
  const next = seeded(seed)
  const out: string[] = []
  for (let i = 0; i < words; i++) out.push(WORDS[Math.floor(next() * WORDS.length)]!)
  const s = out.join(" ")
  return s.charAt(0).toUpperCase() + s.slice(1) + "."
}

export const LONG_OUTPUT = Array.from({ length: 60 }, (_, i) =>
  `step ${String(i + 1).padStart(2, "0")}  upload chunk ${i * 64}-${i * 64 + 63}  ok  ${(12 + (i * 7) % 30)} ms`,
).join("\n")

export const LONG_BODY = Array.from({ length: 40 }, (_, i) => filler(500 + i, 40)).join("\n\n")

export type World = {
  rows: Map<string, Row>
  drafts: Map<string, Local>
  // Older messages per conversation, ascending by position.
  archive: Map<string, Message[]>
  bodies: Map<string, string>
}

const keyOf = (r: { kind: string, id: string }) => `${r.kind}\u0000${r.id}`

export function message(conversationId: string, position: number, ms: number, rest: Partial<Message> & ({ body: string } | { item: HarnessItem } | { bodyRef: string })): Message {
  return {
    kind: "message", id: `${conversationId}-m${position}`, rev: "1", conversationId,
    at: at(ms), position: String(position), author: "agent", state: "complete", ...rest,
  } as Message
}

export function assistant(id: string, seq: number, ms: number, text: string, partial = false): HarnessItem {
  return { id, seq, at: at(ms), kind: "assistant", assistant: { text, partial } }
}

export function run(conversationId: string, n: number, phase: Run["phase"], startMs: number, endMs: number | null): Run {
  return {
    kind: "run", id: `${conversationId}-u${n}`, rev: "1", conversationId, generation: "g1",
    startedAt: at(startMs), endedAt: endMs === null ? null : at(endMs), phase,
  }
}

export function request(conversationId: string, n: number, rest: Partial<Request>): Request {
  return {
    kind: "request", id: `${conversationId}-q${n}`, rev: "1", conversationId, generation: "g1",
    runId: `${conversationId}-u1`, question: "Allow this command?",
    action: { kind: "command", target: "workspace", command: "pnpm test" },
    choices: [{ id: "allow_once", label: "Allow once" }, { id: "deny", label: "Deny" }],
    state: "open", responseMode: "live", ...rest,
  }
}

export function buildWorld(): World {
  const rows = new Map<string, Row>()
  const put = (r: Row) => rows.set(keyOf(r), r)
  const drafts = new Map<string, Local>()
  const archive = new Map<string, Message[]>()
  const bodies = new Map<string, string>()

  JOBS.forEach(([id, p, agent, title, role], i) => {
    const project = PROJECTS[p]!
    const t0 = -3_600_000 + i * 120_000
    const live = ["approval", "streaming", "tool", "answered", "vanishes", "terminal", "history"].includes(role)
    const phase: Run["phase"] = role === "failed" ? "failed" : role === "stopped" ? "stopped"
      : role === "approval" || role === "answered" || role === "vanishes" || role === "terminal" ? "waiting"
      : live ? "running" : "completed"
    const ended = live ? null : t0 + 300_000
    const conv: Conversation = {
      kind: "conversation", id, rev: "1", projectId: project.id, projectName: project.name,
      updatedAt: at(ended ?? t0 + 600_000), title, agent, route: "terminal", generation: "g1",
      availability: role === "offline" ? "offline" : "online",
      actions: role === "offline" ? [] : ["send", "stop"], sessionId: `s-${id}`,
      history: role === "history" ? "complete" : "complete",
      ...(live ? { activeRunId: `${id}-u1` } : {}),
    }
    if (role === "offline") conv.updatedAt = at(t0)
    put(run(id, 1, role === "offline" ? "unknown" : phase, t0, role === "offline" ? null : ended))
    if (role === "idle") put(run(id, 0, "completed", t0 - 900_000, t0 - 600_000))

    put(message(id, 1, t0, { author: "user", body: title + "." }))
    put(message(id, 2, t0 + 20_000, { item: assistant(`${id}-i2`, 2, t0 + 20_000, filler(i, 30)) }))
    let pos = 3
    if (role === "approval") {
      put(request(id, 1, { question: "Run the invoice tests?", action: { kind: "command", target: "atlas", command: LONG_COMMAND } }))
      put(message(id, pos++, t0 + 40_000, { requestId: `${id}-q1`, runId: `${id}-u1`, body: "Asks to run a command." }))
    }
    if (role === "answered" || role === "vanishes") {
      const q = role === "answered"
        ? request(id, 1, { question: "Which branch should the notes target?", action: { kind: "question", target: "harbor" },
          choices: [{ id: "main", label: "main" }, { id: "next", label: "next" }] })
        : request(id, 1, { question: "Delete the flags marked unused?", action: { kind: "command", target: "harbor", command: "pnpm flags prune --unused" } })
      put(q)
      put(message(id, pos++, t0 + 40_000, { requestId: q.id, runId: `${id}-u1`, body: q.question }))
    }
    if (role === "terminal") {
      put(request(id, 1, { question: "Three setup questions", action: { kind: "question", target: "ledger" },
        choices: [{ id: "form", label: "Open form" }], responseMode: "terminal" }))
    }
    if (role === "streaming") {
      put(message(id, pos++, t0 + 40_000, { state: "streaming", runId: `${id}-u1`, item: assistant(`${id}-i3`, 3, t0 + 40_000, "", true) }))
    }
    if (role === "tool") {
      put(message(id, pos++, t0 + 40_000, { runId: `${id}-u1`, item: {
        id: `${id}-i3`, seq: 3, at: at(t0 + 40_000), kind: "tool", tool: {
          callId: "call-1", name: "bash", title: "Upload the test fixtures in chunks", category: "shell",
          subject: { kind: "command", text: "pnpm run upload:fixtures --chunk=64" }, state: "running",
          startedAt: at(t0 + 40_000), endedAt: null,
        },
      } }))
      put(message(id, pos++, t0 + 50_000, { bodyRef: `${id}-b1`, runId: `${id}-u1` }))
      bodies.set(`${id}-m${pos - 1}`, LONG_BODY)
    }
    if (role === "draft") drafts.set(id, { conversationId: id, rev: "d1", text: "Also list the rollback steps for each table." })
    if (role === "history") {
      // 120 older messages live only in the archive; the copy holds the last few.
      const older: Message[] = []
      for (let k = 1; k <= 120; k++) {
        older.push(message(id, k, t0 - (121 - k) * 60_000, k % 2
          ? { author: "user", body: `Question ${k}: ${filler(k, 8)}` }
          : { item: assistant(`${id}-a${k}`, k, t0 - (121 - k) * 60_000, filler(1000 + k, 24)) }))
      }
      archive.set(id, older)
      rows.delete(keyOf({ kind: "message", id: `${id}-m1` }))
      rows.delete(keyOf({ kind: "message", id: `${id}-m2` }))
      for (let k = 121; k <= 124; k++) put(message(id, k, t0 + k * 1000, { item: assistant(`${id}-a${k}`, k, t0 + k * 1000, filler(2000 + k, 20)) }))
    }
    put(conv)
  })
  return { rows, drafts, archive, bodies }
}
