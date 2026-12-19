// Builds the sample's records from the hand-written stories. All times are
// relative to the moment the sample starts, so runs last minutes and
// finished work lies hours or days back.

import type { HarnessItem } from "../seam/harness";
import type { Conversation, Message, Request, Row, Run } from "../seam/records";
import type { Local } from "../seam/types";
import { SAMPLE_PATCHES } from "./sample-patches";
import { PASSAGES, STORIES_B, uploadLog } from "./sample-stories-more";
import { STORIES_A, type Stop, type Story } from "./sample-stories";

// Each project carries the mark a helper would keep for it.
export const PROJECTS = [
  { id: "p-atlas", name: "atlas", mark: "atlas" },
  { id: "p-harbor", name: "harbor", mark: "harbor" },
  { id: "p-ledger", name: "ledger", mark: "ledger" },
  { id: "p-meadow", name: "meadow", mark: "meadow" },
] as const

export const STORIES: Story[] = [...STORIES_A, ...STORIES_B]

// Turns milliseconds relative to the start into a protocol timestamp.
export type Clock = (ms: number) => string

export function clock(start: number): Clock {
  return (ms) => new Date(Math.floor((start + ms) / 1000) * 1000).toISOString().replace(".000Z", "Z")
}

const MINUTE = 60_000

export type World = {
  rows: Map<string, Row>
  drafts: Map<string, Local>
  // Older messages per conversation, ascending by position.
  archive: Map<string, Message[]>
  bodies: Map<string, string>
  // Patch text per change.
  patches: Map<string, string>
}

export const keyOf = (r: { kind: string, id: string }) => `${r.kind}\u0000${r.id}`

export function message(at: Clock, conversationId: string, id: string, position: number, ms: number,
  rest: Partial<Message> & ({ body: string } | { item: HarnessItem } | { bodyRef: string })): Message {
  return {
    kind: "message", id, rev: "1", conversationId, at: at(ms), position: String(position),
    author: "agent", state: "complete", runId: `${conversationId}-u1`, ...rest,
  } as Message
}

export function assistant(at: Clock, id: string, seq: number, ms: number, text: string, partial = false): HarnessItem {
  return { id, seq, at: at(ms), kind: "assistant", assistant: { text, partial } }
}

function stopMessage(at: Clock, s: Story, stop: Stop, id: string, pos: number, ms: number, end: number | null, world: World): Message {
  const base = { at: at(ms) }
  const item = (rest: Partial<HarnessItem>) => ({ id: `${id}-i`, seq: pos, ...base, ...rest }) as HarnessItem
  if ("user" in stop) return message(at, s.id, id, pos, ms, { author: "user", body: stop.user })
  if ("say" in stop) return message(at, s.id, id, pos, ms, { item: assistant(at, `${id}-i`, pos, ms, stop.say) })
  if ("stream" in stop) {
    return message(at, s.id, id, pos, ms, { state: "streaming", item: assistant(at, `${id}-i`, pos, ms, "", true) })
  }
  if ("ask" in stop) return message(at, s.id, id, pos, ms, { body: stop.ask, requestId: `${s.id}-q1` })
  if ("form" in stop) {
    const requestId = `${s.id}-q1`
    return message(at, s.id, id, pos, ms, { requestId, item: item({ kind: "question", question: { questions: stop.form, answerable: false, requestId } }) })
  }
  if ("notice" in stop) return message(at, s.id, id, pos, ms, { item: item({ kind: "notice", notice: stop.notice }) })
  if ("long" in stop) {
    world.bodies.set(id, uploadLog())
    return message(at, s.id, id, pos, ms, { bodyRef: `${id}-body` })
  }
  const t = stop.tool
  const running = t.running === true
  const took = 2_000 + (pos * 1_700) % 9_000
  const ended = running ? null : at(Math.min(ms + took, end ?? -5_000))
  return message(at, s.id, id, pos, ms, {
    item: item({
      kind: "tool", tool: {
        callId: `${id}-call`, name: t.name, title: t.title, category: t.category,
        subject: t.command ? { kind: "command", text: t.command } : t.file ? { kind: "file", text: t.file } : null,
        state: running ? "running" : t.exit ? "failed" : "ok", startedAt: at(ms), endedAt: ended,
        ...(t.output !== undefined ? { output: t.output } : {}),
        ...(t.exit !== undefined ? { exitCode: t.exit } : {}),
        ...(t.files ? { files: t.files } : {}),
      },
    }),
  })
}

export function buildWorld(at: Clock): World {
  const world: World = { rows: new Map(), drafts: new Map(), archive: new Map(), bodies: new Map(), patches: new Map() }
  const put = (r: Row) => world.rows.set(keyOf(r), r)

  for (const s of STORIES) {
    const project = PROJECTS[s.project]!
    const start = -s.began * MINUTE
    const end = s.ran === null ? null : start + s.ran * MINUTE
    // Stops spread over the run; a live one leaves the last few seconds open.
    const span = (end ?? -20_000) - start
    const first = s.id === "c05" ? 121 : 1
    let last = start
    s.stops.forEach((stop, i) => {
      const pos = first + i
      const ms = start + Math.round(span * (i + 0.5) / s.stops.length)
      last = ms
      put(stopMessage(at, s, stop, stop.id ?? `${s.id}-m${pos}`, pos, ms, end, world))
    })
    const run: Run = {
      kind: "run", id: `${s.id}-u1`, rev: "1", conversationId: s.id, generation: "g1",
      startedAt: at(start), endedAt: end === null ? null : at(end), phase: s.phase,
      ...(s.reason ? { reason: s.reason } : {}),
    }
    put(run)
    if (s.request) {
      const r: Request = {
        kind: "request", id: `${s.id}-q1`, rev: "1", conversationId: s.id, generation: "g1", runId: run.id,
        question: "", action: { kind: "command", target: project.name }, state: "open", responseMode: "live",
        choices: [{ id: "allow_once", label: "Allow once" }, { id: "deny", label: "Deny" }], ...s.request,
      } as Request
      put(r)
    }
    const conv: Conversation = {
      kind: "conversation", id: s.id, rev: "1", projectId: project.id, projectName: project.name,
      projectMark: { mark: project.mark, tint: project.mark },
      updatedAt: at(end ?? last), title: s.title, agent: s.agent, route: "terminal", generation: "g1",
      availability: s.availability ?? "online",
      actions: s.availability === "offline" ? [] : end === null ? ["send", "stop"] : ["send"],
      sessionId: `session-${s.id}`, history: "complete",
      ...(end === null ? { activeRunId: run.id } : {}),
    }
    put(conv)
  }

  // The billing job's changes, one per file, as a helper records them for a run.
  SAMPLE_PATCHES.forEach((p, i) => {
    const id = `c01-d${i + 1}`
    world.patches.set(id, p.text)
    put({ kind: "change", id, rev: "1", conversationId: "c01", runId: "c01-u1", base: "sample", head: "worktree", path: p.path, patchRef: `${id}-patch` })
  })

  // A long history for the queue job, read back in pages.
  const older: Message[] = []
  for (let k = 1; k <= 120; k++) {
    const [user, agent] = PASSAGES[Math.floor((k - 1) / 2) % PASSAGES.length]!
    const ms = -(9 * 24 * 60 - k * 90) * MINUTE
    older.push(k % 2
      ? message(at, "c05", `c05-m${k}`, k, ms, { author: "user", body: user, runId: "c05-u0" })
      : message(at, "c05", `c05-m${k}`, k, ms, { item: assistant(at, `c05-a${k}`, k, ms, agent), runId: "c05-u0" }))
  }
  world.archive.set("c05", older)
  world.drafts.set("c09", { conversationId: "c09", rev: "d1", text: "Also list the rollback steps for each step." })
  return world
}
