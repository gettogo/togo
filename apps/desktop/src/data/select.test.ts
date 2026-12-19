import { describe, expect, it } from "vitest";
import type { Row } from "../seam/records";
import { conv, msg, req, run } from "./rows";
import { rowKey } from "./store";
import { decisionsBlocked, jobs, lastRun, line, openQuestion, question, redirect } from "./select";
import type { History, Snapshot, Stored } from "./view";

function snap(rows: Stored[], rest: Partial<Snapshot> = {}): Snapshot {
  const map = new Map<string, Stored>()
  for (const r of rows) map.set(r.kind === "unreadable" ? rowKey(r.key!.kind, r.key!.id) : rowKey(r.kind, (r as Row).id), r)
  return {
    sync: "live", connection: null, stream: "w1", hostId: "h", epoch: "e", cursor: "k",
    rows: map, incomplete: false, bodies: new Map(), history: new Map(), drafts: new Map(),
    gone: new Map(), helperChange: null, closing: false, answers: new Map(), answering: true, patches: new Map(), ...rest,
  }
}

describe("jobs", () => {
  it("groups by project with the ones that need a person first", () => {
    const s = snap([
      conv("a", { projectId: "p1", updatedAt: "2026-12-16T10:00:03Z" }),
      conv("b", { projectId: "p1", updatedAt: "2026-12-16T10:00:01Z" }),
      conv("c", { projectId: "p2", updatedAt: "2026-12-16T10:00:09Z" }),
      conv("d", { projectId: "p3", updatedAt: "2026-12-16T10:00:00Z", projectName: "shop" }),
      req("q1", { conversationId: "b" }),
      req("q2", { conversationId: "d", generation: "g0" }),
      req("q3", { conversationId: "d", state: "answered" }),
    ])
    const p = jobs(s)
    expect(p.map((x) => x.projectId)).toEqual(["p1", "p2", "p3"])
    expect(p[0]!.jobs.map((j) => [j.conversation.id, j.state])).toEqual([["b", "needsYou"], ["a", "updated"]])
    expect(p[2]).toMatchObject({ name: "shop", needsYou: 0 })
  })

  it("claims an outcome only from a run that recorded one and skips merged conversations", () => {
    const s = snap([
      conv("a"), conv("b"), conv("c", { activeRunId: "r3" }), conv("old", { supersededBy: "a" }),
      run("r1", { conversationId: "a", endedAt: "2026-12-16T10:01:00Z", phase: "failed" }),
      run("r2", { conversationId: "b", endedAt: "2026-12-16T10:01:00Z", phase: "unknown" }),
      run("r3", { conversationId: "c" }),
    ])
    const states = Object.fromEntries(jobs(s)[0]!.jobs.map((j) => [j.conversation.id, j.state]))
    expect(states).toEqual({ a: "failed", b: "updated", c: "running" })
    expect(redirect(s, "old")).toBe("a")
  })

  it("picks the last run by end, start, then id bytes", () => {
    const e = "2026-12-16T10:01:00Z"
    expect(lastRun([run("b", { endedAt: e }), run("a", { endedAt: e }), run("z", { endedAt: null })])!.id).toBe("b")
    expect(lastRun([run("a", { endedAt: e }), run("b", { endedAt: "2026-12-16T10:00:00Z" })])!.id).toBe("a")
  })
})

describe("line", () => {
  it("places requests after the message that asks and runs after their last message", () => {
    const s = snap([
      conv("c1"), msg("m2", "2", { runId: "u1", requestId: "q1" }), msg("m1", "1", { runId: "u1" }),
      msg("m3", "3", { runId: "u2" }), req("q1"), req("q9"), run("u1"), run("u2"), run("u3"),
    ])
    const order = line(s, "c1").entries.map((e) => e.kind === "message" ? e.message.id : e.kind === "request" ? e.request.id : e.kind === "run" ? e.run.id : "?")
    expect(order).toEqual(["m1", "m2", "q1", "u1", "m3", "u2", "u3", "q9"])
  })

  it("never names the last visible message current while history is loading or cut", () => {
    for (const history of ["loading", "unavailable"] as const) {
      const s = snap([conv("c1", { history, ...(history === "unavailable" ? { historyReason: "gone" } : {}) }), msg("m1", "1")])
      expect(line(s, "c1").current).toBeNull()
    }
    expect(line(snap([conv("c1", { history: "partial" }), msg("m1", "1")]), "c1").current).toBe("m1")
    expect(line(snap([conv("c1", { latestMessageId: "m9" }), msg("m1", "1")]), "c1").current).toBeNull()
  })

  it("puts history pages before live messages without duplicates", () => {
    const h: History = {
      anchor: "m5", next: null, loading: false, refreshing: false, done: true, error: null,
      entries: new Map([["m4", msg("m4", "4")], ["m5", msg("m5", "5", { body: "old" })]]),
    }
    const l = line(snap([conv("c1"), msg("m5", "5")], { history: new Map([["c1", h]]) }), "c1")
    expect(l.entries.map((e) => e.kind === "message" && [e.message.id, e.live])).toEqual([["m4", false], ["m5", true]])
    expect(l.canLoadOlder).toBe(false)
  })
})

describe("question", () => {
  it("shows an open question, then its result when it closes with one", () => {
    const open = snap([conv("c1"), req("q1")])
    expect(openQuestion(open, "c1")).toMatchObject({ phase: "open", outcome: null, gone: false })
    const done = snap([conv("c1"), req("q1", { state: "answered", rev: "2", outcome: { decision: "allowed", choiceId: "allow" } })])
    expect(question(done, "q1")).toMatchObject({ phase: "closed", outcome: { decision: "allowed" } })
    expect(openQuestion(done, "c1")).toBeNull()
  })

  it("says closed without a result when the record names none or the request left", () => {
    const expired = snap([conv("c1"), req("q1", { state: "expired" })])
    expect(question(expired, "q1")).toMatchObject({ phase: "closed", outcome: null })
    const left = snap([conv("c1")], { gone: new Map([["q1", req("q1")]]) })
    expect(question(left, "q1")).toMatchObject({ phase: "closed", outcome: null, gone: true })
  })

  it("marks terminal-only forms and blocks decisions on unreadable requests", () => {
    const s = snap([conv("c1"), req("q1", { responseMode: "terminal" }), { kind: "unreadable", key: { kind: "request", id: "q2" } }])
    expect(question(s, "q1")!.terminalOnly).toBe(true)
    expect(decisionsBlocked(s, "q2")).toBe(true)
    expect(decisionsBlocked(s, "q1")).toBe(false)
    expect(decisionsBlocked({ ...s, incomplete: true }, "q1")).toBe(true)
  })
})

describe("current requests", () => {
  it("keeps a request of an older generation apart from what is asked now", () => {
    const s = snap([conv("c1", { generation: "g2" }), req("q1", { generation: "g1" })])
    expect(question(s, "q1")!.current).toBe(false)
    expect(jobs(s)[0]!.jobs[0]!.needsYou).toBe(false)
  })

  it("keeps a question on a run of its own current after another turn becomes active", () => {
    const s = snap([conv("c1", { activeRunId: "turn-1" }), run("turn-1"), req("q1", { runId: "run-q1" })])
    expect(question(s, "q1")!.current).toBe(true)
    expect(jobs(s)[0]!.jobs[0]!.needsYou).toBe(true)
    expect(openQuestion(s, "c1")).not.toBeNull()
  })
})
