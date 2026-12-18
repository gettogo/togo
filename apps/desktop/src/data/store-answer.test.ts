import { beforeEach, describe, expect, it } from "vitest";
import type { Receipt } from "../seam/records";
import { FakeNative, flush, ManualTimers } from "./fake-native";
import { conv, req, state } from "./rows";
import { answerable } from "./select";
import { createStore, type Store } from "./store";

let native: FakeNative
let store: Store

const copy = (entries: unknown[], st = state()) => ({
  type: "copy", hostId: "h1", epoch: "e1", cursor: "k1", state: st, part: 0, last: true, entries, drafts: [],
}) as never
const batch = (entries: unknown[]) => ({
  type: "batch", cursor: "k2", part: 0, last: true, entries, drafts: [], remove: [], grow: [],
}) as never
const receipt = (rest: Partial<Receipt> = {}): Receipt => ({ kind: "receipt", id: "cmd1", rev: "1", state: "applied", requestId: "q1", ...rest })
const two = [{ id: "allow", label: "Allow" }, { id: "deny", label: "Deny" }]
const can = [conv("c1", { actions: ["answer"] }), req("q1", { choices: two })]
const sent = () => native.asks.filter((a) => a.ask.op === "answer").map((a) => a.ask)
const entry = () => store.getSnapshot().answers.get("q1")

async function open(entries: unknown[] = can, st = state()) {
  store.start()
  native.reply("subscribe", { ok: true })
  await flush()
  native.emit(copy(entries, st))
  await flush()
}

beforeEach(() => {
  native = new FakeNative()
  store = createStore(native, { timers: new ManualTimers(), retry: { base: 100, max: 1_000, attempts: 3 } })
})

describe("what may be answered from here", () => {
  const off: [string, unknown[], ReturnType<typeof state>?][] = [
    ["the conversation does not offer answers", [conv("c1"), req("q1")]],
    ["the question is answered in the terminal only", [conv("c1", { actions: ["answer"] }), req("q1", { responseMode: "terminal" })]],
    ["the question waits for a message", [conv("c1", { actions: ["answer"] }), req("q1", { responseMode: "message" })]],
    ["an answer is already on its way", [conv("c1", { actions: ["answer"] }), req("q1", { state: "claimed" })]],
    ["an earlier answer is in doubt", [conv("c1", { actions: ["answer"] }), req("q1", { state: "uncertain" })]],
    ["the question belongs to an earlier generation", [conv("c1", { actions: ["answer"], generation: "g2" }), req("q1")]],
    ["every choice needs typed text", [conv("c1", { actions: ["answer"] }), req("q1", { choices: [{ id: "other", label: "Other", acceptsText: true }] })]],
    ["a request in the copy could not be read", [...can, { kind: "unreadable", key: null }]],
    ["the helper is not being followed", can, state("offline")],
  ]
  for (const [name, entries, st] of off) {
    it(`nothing while ${name}`, async () => {
      await open(entries, st)
      expect(answerable(store.getSnapshot(), "q1")).toBeNull()
      await store.answer("q1", "allow")
      expect(sent()).toEqual([])
    })
  }

  it("offers the choices that need no text, at the revision shown", async () => {
    await open([conv("c1", { actions: ["answer"] }), req("q1", { rev: "7", choices: [...two, { id: "other", label: "Other", acceptsText: true }] })])
    expect(answerable(store.getSnapshot(), "q1")).toEqual({ rev: "7", choices: ["allow", "deny"] })
    await store.answer("q1", "other")
    await store.answer("q1", "nope")
    expect(sent()).toEqual([])
  })
})

describe("one answer", () => {
  it("names the stream, the request, the revision shown and the choice, and nothing else", async () => {
    await open()
    void store.answer("q1", "deny")
    expect(sent()).toEqual([{ op: "answer", stream: "w1", requestId: "q1", requestRev: "1", choiceId: "deny" }])
    expect(entry()).toEqual({ rev: "1", choiceId: "deny", phase: "sending" })
  })

  it("goes out once however often it is pressed while on its way", async () => {
    await open()
    void store.answer("q1", "allow")
    void store.answer("q1", "allow")
    void store.answer("q1", "deny")
    expect(sent()).toHaveLength(1)
  })

  it("stays sent, and off, until the record changes", async () => {
    await open()
    const done = store.answer("q1", "allow")
    native.reply("answer", { receipt: receipt() })
    await done
    expect(entry()?.phase).toBe("sent")
    await store.answer("q1", "allow")
    expect(sent()).toHaveLength(1)
    native.emit(batch([req("q1", { rev: "2", choices: two, state: "answered", outcome: { decision: "allowed", choiceId: "allow" } })]))
    await flush()
    expect(entry()).toBeUndefined()
  })

  for (const [name, reply] of [
    ["the bridge broke after the call", null],
    ["the native side wrote it and heard nothing", { error: "unknown" }],
    ["the helper could not confirm delivery", { receipt: receipt({ state: "uncertain", reason: "delivery_unknown" }) }],
  ] as const) {
    it(`is never sent again when ${name}`, async () => {
      await open()
      const done = store.answer("q1", "allow")
      if (reply) native.reply("answer", reply)
      else native.fail("answer")
      await done
      expect(entry()?.phase).toBe("unknown")
      expect(answerable(store.getSnapshot(), "q1")).toBeNull()
      await store.answer("q1", "allow")
      await store.answer("q1", "deny")
      expect(sent()).toHaveLength(1)
    })
  }

  for (const error of ["offline", "stale", "busy", "inactive", "closed"] as const) {
    it(`can be given again when nothing was written: ${error}`, async () => {
      await open()
      const done = store.answer("q1", "allow")
      native.reply("answer", { error })
      await done
      expect(entry()).toEqual({ rev: "1", choiceId: "allow", phase: "refused", reason: error })
      void store.answer("q1", "deny")
      expect(sent()).toHaveLength(2)
    })
  }

  it("shows the helper's reason when it turns the answer down", async () => {
    await open()
    const done = store.answer("q1", "allow")
    native.reply("answer", { receipt: receipt({ state: "refused", reason: "already_claimed" }) })
    await done
    expect(entry()).toEqual({ rev: "1", choiceId: "allow", phase: "refused", reason: "already_claimed" })
  })

  it("turns answering off for good when the helper takes no answers", async () => {
    await open()
    const done = store.answer("q1", "allow")
    native.reply("answer", { error: "unsupported" })
    await done
    expect(store.getSnapshot().answering).toBe(false)
    expect(answerable(store.getSnapshot(), "q1")).toBeNull()
  })
})

describe("an answer and its record", () => {
  it("a reply for a question that changed meanwhile changes nothing", async () => {
    await open()
    const done = store.answer("q1", "allow")
    native.emit(batch([req("q1", { rev: "2", choices: two, question: "Run it on production?" })]))
    await flush()
    expect(entry()).toBeUndefined()
    native.reply("answer", { receipt: receipt({ state: "refused", reason: "conflict" }) })
    await done
    expect(entry()).toBeUndefined()
    // The new question is a new decision.
    expect(answerable(store.getSnapshot(), "q1")).toEqual({ rev: "2", choices: ["allow", "deny"] })
  })

  it("ends when the request leaves the live set", async () => {
    await open()
    void store.answer("q1", "allow")
    native.emit({ type: "batch", cursor: "k2", part: 0, last: true, entries: [], drafts: [], remove: [{ kind: "request", id: "q1" }], grow: [] } as never)
    await flush()
    expect(entry()).toBeUndefined()
  })

  it("ends when the scope is lost, and a late reply does not bring it back", async () => {
    await open()
    const done = store.answer("q1", "allow")
    native.emit({ type: "reset", reason: "scope" } as never)
    await flush()
    expect(entry()).toBeUndefined()
    native.reply("answer", { receipt: receipt() }, "w1")
    await done
    expect(entry()).toBeUndefined()
  })
})
