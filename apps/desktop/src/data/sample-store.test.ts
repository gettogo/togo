// The store over the sample port: what the views will see in development.

import { describe, expect, it } from "vitest";
import { samplePort } from "./sample";
import { changeFor, draft, jobs, line, openQuestion, question } from "./select";
import { createStore } from "./store";

const settle = async () => { for (let i = 0; i < 200; i++) await Promise.resolve() }

async function setup() {
  const port = samplePort({ start: Date.parse("2026-12-16T09:00:00Z") })
  const store = createStore(port)
  store.start()
  await settle()
  const play = async (ms: number) => {
    for (let t = 0; t < ms; t += 250) { port.step(250); await settle() }
  }
  return { port, store, play, s: () => store.getSnapshot() }
}

describe("store over the sample port", () => {
  it("lists 21 jobs with the waiting ones first", async () => {
    const { s } = await setup()
    expect(s().sync).toBe("live")
    const projects = jobs(s())
    expect(projects.flatMap((p) => p.jobs)).toHaveLength(21)
    expect(projects[0]!.jobs[0]).toMatchObject({ needsYou: true })
    const c01 = openQuestion(s(), "c01")!
    expect(c01.request.action.command!.length).toBeGreaterThan(200)
    expect(openQuestion(s(), "c14")!.terminalOnly).toBe(true)
    expect(jobs(s()).flatMap((p) => p.jobs).find((j) => j.conversation.id === "c12")!.state).toBe("offline")
  })

  it("streams text, finishes a tool and closes two questions", async () => {
    const { s, play } = await setup()
    await play(2_000)
    const streaming = line(s(), "c02").entries.find((e) => e.kind === "message" && e.message.id === "c02-live")
    expect(streaming?.kind === "message" && streaming.message.item?.kind === "assistant" && streaming.message.item.assistant.text.length).toBeGreaterThan(50)
    await play(9_000)
    expect(question(s(), "c07-q1")).toMatchObject({ phase: "closed", outcome: { choiceId: "next" } })
    expect(question(s(), "c08-q1")).toMatchObject({ phase: "closed", outcome: null, gone: true })
    const tool = line(s(), "c06").entries.find((e) => e.kind === "message" && e.message.id === "c06-run")
    expect(tool?.kind === "message" && tool.message.item?.kind === "tool" && tool.message.item.tool.state).toBe("ok")
    expect(tool?.kind === "message" && tool.message.item?.kind === "tool" && new TextEncoder().encode(tool.message.item.tool.output).length).toBeLessThanOrEqual(4096)
  })

  it("tells the invoice story: the question closes and the tests pass", async () => {
    const { s, play } = await setup()
    const before = line(s(), "c01").entries.filter((e) => e.kind === "message")
    expect(before.length).toBeGreaterThanOrEqual(8)
    expect(openQuestion(s(), "c01")!.phase).toBe("open")
    await play(25_000)
    expect(question(s(), "c01-q1")).toMatchObject({ phase: "closed", outcome: { decision: "allowed" } })
    const tests = line(s(), "c01").entries.find((e) => e.kind === "message" && e.message.id === "c01-tests")
    expect(tests?.kind === "message" && tests.message.item?.kind === "tool" && tests.message.item.tool.output).toContain("64 passed")
    const job = jobs(s()).flatMap((p) => p.jobs).find((j) => j.conversation.id === "c01")!
    expect(job.state).toBe("completed")
    expect(line(s(), "c01").current).toBe("c01-done")
  })

  it("loses the connection, keeps the picture and returns with a fresh copy", async () => {
    const { s, play } = await setup()
    await play(12_500)
    expect(s().connection?.phase).toBe("offline")
    expect(jobs(s()).flatMap((p) => p.jobs)).toHaveLength(21)
    expect(line(s(), "c05").entries.some((e) => e.kind === "message" && e.message.id === "c05-found")).toBe(false)
    await play(3_000)
    expect(s()).toMatchObject({ sync: "live", stream: "w2" })
    expect(s().connection?.phase).toBe("following")
    expect(line(s(), "c05").current).toBe("c05-found")
  })

  it("pages history, reads a long body and keeps a draft on conflict", async () => {
    const { s, store, play } = await setup()
    store.loadOlder("c05")
    await settle()
    store.loadOlder("c05")
    await settle()
    expect(line(s(), "c05").entries.filter((e) => e.kind === "message")).toHaveLength(54)
    store.loadBody("c06-log")
    await settle()
    const body = line(s(), "c06").entries.find((e) => e.kind === "message" && e.message.id === "c06-log")
    expect(body?.kind === "message" && body.text?.state === "ready" && body.text.text.split("\n").length).toBeGreaterThan(500)
    store.editDraft("c09", "Mine, typed here.")
    await play(5_000)
    await store.saveDraft("c09")
    expect(draft(s(), "c09")).toMatchObject({ text: "Mine, typed here.", conflict: { rev: "d2" }, dirty: true })
  })

  it("reads the lines of each file the billing job changed", async () => {
    const { store, s } = await setup()
    const counts: [string, number, number][] = [["src/billing/money.ts", 31, 0], ["src/billing/invoices/total.ts", 3, 2],
      ["src/billing/pdf/format.ts", 2, 1], ["src/billing/tax/lines.ts", 2, 2], ["src/billing/invoices/rounding.test.ts", 58, 0]]
    for (const [path, add, del] of counts) {
      const c = changeFor(s(), "c01", "c01-u1", path)!
      store.loadPatch(c.id)
      await settle()
      const p = s().patches.get(c.id)
      expect(p?.state === "ready" && p.file).toMatchObject({ path, add, del })
    }
    expect(changeFor(s(), "c02", "c02-u1", "src/billing/money.ts")).toBeUndefined()
  })
})
