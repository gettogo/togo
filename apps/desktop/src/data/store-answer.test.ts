import { beforeEach, describe, expect, it } from "vitest";
import type { Receipt } from "../seam/records";
import { FakeNative, flush, ManualTimers } from "./fake-native";
import { conv, req, state } from "./rows";
import { answerable, question } from "./select";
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
// What a press saw: the stream bound now and the revision in the copy now.
const shown = (rest: Partial<{ stream: string | null, rev: string }> = {}) => {
  const r = store.getSnapshot().rows.get("request\u0000q1")
  return { stream: store.getSnapshot().stream, requestId: "q1", rev: r?.kind === "request" ? r.rev : "1", ...rest }
}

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
    ["a new run has replaced the one that asked", [conv("c1", { actions: ["answer"], activeRunId: "other" }), req("q1")]],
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
      await store.answer(shown(), "allow")
      expect(sent()).toEqual([])
    })
  }

  it("offers the choices that need no text, at the revision shown", async () => {
    await open([conv("c1", { actions: ["answer"] }), req("q1", { rev: "7", choices: [...two, { id: "other", label: "Other", acceptsText: true }] })])
    expect(answerable(store.getSnapshot(), "q1")).toEqual({ rev: "7", choices: ["allow", "deny"] })
    await store.answer(shown(), "other")
    await store.answer(shown(), "nope")
    expect(sent()).toEqual([])
  })
})

describe("one answer", () => {
  it("names the stream, the request, the revision shown and the choice, and nothing else", async () => {
    await open()
    void store.answer(shown(), "deny")
    expect(sent()).toEqual([{ op: "answer", stream: "w1", requestId: "q1", requestRev: "1", choiceId: "deny" }])
    expect(entry()).toEqual({ rev: "1", choiceId: "deny", phase: "sending" })
  })

  it("goes out once however often it is pressed while on its way", async () => {
    await open()
    void store.answer(shown(), "allow")
    void store.answer(shown(), "allow")
    void store.answer(shown(), "deny")
    expect(sent()).toHaveLength(1)
  })

  it("stays sent, and off, until the record changes", async () => {
    await open()
    const done = store.answer(shown(), "allow")
    native.reply("answer", { receipt: receipt() })
    await done
    expect(entry()?.phase).toBe("sent")
    await store.answer(shown(), "allow")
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
      const done = store.answer(shown(), "allow")
      if (reply) native.reply("answer", reply)
      else native.fail("answer")
      await done
      expect(entry()?.phase).toBe("unknown")
      expect(answerable(store.getSnapshot(), "q1")).toBeNull()
      await store.answer(shown(), "allow")
      await store.answer(shown(), "deny")
      expect(sent()).toHaveLength(1)
    })
  }

  for (const error of ["offline", "stale", "busy", "inactive", "closed"] as const) {
    it(`can be given again when nothing was written: ${error}`, async () => {
      await open()
      const done = store.answer(shown(), "allow")
      native.reply("answer", { error })
      await done
      expect(entry()).toEqual({ rev: "1", choiceId: "allow", phase: "refused", reason: error })
      void store.answer(shown(), "deny")
      expect(sent()).toHaveLength(2)
    })
  }

  it("shows the helper's reason when it turns the answer down", async () => {
    await open()
    const done = store.answer(shown(), "allow")
    native.reply("answer", { receipt: receipt({ state: "refused", reason: "already_claimed" }) })
    await done
    expect(entry()).toEqual({ rev: "1", choiceId: "allow", phase: "refused", reason: "already_claimed" })
  })

  it("turns answering off for good when the helper takes no answers", async () => {
    await open()
    const done = store.answer(shown(), "allow")
    native.reply("answer", { error: "unsupported" })
    await done
    expect(store.getSnapshot().answering).toBe(false)
    expect(answerable(store.getSnapshot(), "q1")).toBeNull()
  })
})

describe("a press and what it saw", () => {
  it("sends nothing for a press that saw an earlier revision, though the choice is still there", async () => {
    await open()
    const press = shown()
    native.emit(batch([req("q1", { rev: "2", choices: two, question: "Run it on production?" })]))
    await flush()
    await store.answer(press, "allow")
    expect(sent()).toEqual([])
    expect(entry()).toBeUndefined()
  })

  it("sends nothing for a press that saw another stream", async () => {
    await open()
    await store.answer(shown({ stream: "w0" }), "allow")
    await store.answer(shown({ stream: null }), "allow")
    expect(sent()).toEqual([])
  })

  it("an old send that ends late does not stand in for the one that followed it", async () => {
    await open()
    const first = store.answer(shown(), "allow")
    const old = native.open("answer")[0]!
    // The scope is lost and the same question comes back at the same revision on a new stream.
    native.emit({ type: "reset", reason: "epoch" } as never)
    await flush()
    native.reply("subscribe", { ok: true })
    await flush()
    native.emit(copy(can))
    await flush()
    expect(store.getSnapshot().stream).toBe("w2")
    const second = store.answer(shown(), "deny")
    expect(sent()).toHaveLength(2)
    native.answerAsk(old, { stream: "w1", error: "stale" })
    await first
    expect(entry()).toEqual({ rev: "1", choiceId: "deny", phase: "sending" })
    native.reply("answer", { error: "unknown" })
    await second
    expect(entry()).toEqual({ rev: "1", choiceId: "deny", phase: "unknown" })
    await store.answer(shown(), "allow")
    expect(sent()).toHaveLength(2)
  })
})

describe("an answer and its record", () => {
  it("a reply for a question that changed meanwhile changes nothing", async () => {
    await open()
    const done = store.answer(shown(), "allow")
    native.emit(batch([req("q1", { rev: "2", choices: two, question: "Run it on production?" })]))
    await flush()
    expect(entry()).toBeUndefined()
    native.reply("answer", { receipt: receipt({ state: "refused", reason: "conflict" }) })
    await done
    expect(entry()).toBeUndefined()
    // The new question is a new decision.
    expect(answerable(store.getSnapshot(), "q1")).toEqual({ rev: "2", choices: ["allow", "deny"] })
  })

  it("outlasts a moment in which the record cannot be read", async () => {
    await open()
    const done = store.answer(shown(), "allow")
    native.reply("answer", { error: "unknown" })
    await done
    native.emit(batch([{ kind: "unreadable", key: { kind: "request", id: "q1" } }]))
    await flush()
    expect(entry()?.phase).toBe("unknown")
    native.emit(batch(can))
    await flush()
    await store.answer(shown(), "deny")
    expect(sent()).toHaveLength(1)
  })

  it("ends when the request leaves the live set", async () => {
    await open()
    void store.answer(shown(), "allow")
    native.emit({ type: "batch", cursor: "k2", part: 0, last: true, entries: [], drafts: [], remove: [{ kind: "request", id: "q1" }], grow: [] } as never)
    await flush()
    expect(entry()).toBeUndefined()
  })

  it("ends when the scope is lost, and a late reply does not bring it back", async () => {
    await open()
    const done = store.answer(shown(), "allow")
    native.emit({ type: "reset", reason: "scope" } as never)
    await flush()
    expect(entry()).toBeUndefined()
    native.reply("answer", { receipt: receipt() }, "w1")
    await done
    expect(entry()).toBeUndefined()
  })
})

describe("forms and typed replies", () => {
  const action = { kind: "question", target: "Choose a branch" }
  const conversation = conv("c1", { agent: "claude", actions: ["answer"] })
  const field = { id: "q", prompt: "Branch?", options: [{ id: "one", label: "Main" }], multi: false, allowText: true }
  const { choices: _choices, ...whole } = req("q1", { action, form: { questions: [field] } })
  const omp = conv("c1", { agent: "omp", actions: ["answer"] })
  const colors = [{ id: "r", label: "Red" }, { id: "g", label: "Green" }]
  it("offers only fixed choices on an older OMP list", async () => {
    await open([omp, req("q1", { action, choices: [...colors, { id: "reply", label: "Reply", acceptsText: true }] })])
    expect(question(store.getSnapshot(), "q1")?.request.choices).toEqual(colors)
    expect(answerable(store.getSnapshot(), "q1")?.choices).toEqual(["r", "g"])
    await store.answer(shown(), { choiceId: "reply", text: "purple" })
    expect(sent()).toEqual([])
    void store.answer(shown(), "g")
    expect(sent()).toMatchObject([{ choiceId: "g" }])
  })
  it("requires one fixed OMP answer even if an older helper advertises optional text", async () => {
    const old = { ...field, options: colors, required: false }
    await open([omp, { ...whole, form: { questions: [old] } }])
    expect(question(store.getSnapshot(), "q1")?.request.form?.questions).toEqual([
      { ...old, required: true, allowText: false },
    ])
    await store.answer(shown(), { answers: [] })
    await store.answer(shown(), { answers: [{ questionId: "q", text: "purple" }] })
    expect(sent()).toEqual([])
    const answers = [{ questionId: "q", optionIds: ["g"] }]
    void store.answer(shown(), { answers })
    expect(sent()).toMatchObject([{ answers }])
  })
  it("leaves OMP forms outside the single choice route in the terminal", async () => {
    const multi = { ...field, options: colors, multi: true }
    await open([omp, { ...whole, form: { questions: [multi] } }])
    expect(question(store.getSnapshot(), "q1")?.terminalOnly).toBe(true)
    expect(answerable(store.getSnapshot(), "q1")).toBeNull()
    await store.answer(shown(), { answers: [{ questionId: "q", optionIds: ["r"] }] })
    expect(sent()).toEqual([])
  })
  it("sends a form once and keeps the answer out of the snapshot", async () => {
    await open([conversation,whole])
    await store.answer(shown(), "one")
    await store.answer(shown(), { answers: [] })
    await store.answer(shown(), { answers: [{ questionId: "q", text: " Main " }] })
    expect(sent()).toHaveLength(0)
    const answers = [{ questionId: "q", text: "  work\n" }]
    void store.answer(shown(), { answers })
    void store.answer(shown(), { answers })
    expect(sent()).toEqual([{ op: "answer", stream: "w1", requestId: "q1", requestRev: "1", answers }])
    expect(entry()).toEqual({ rev: "1", phase: "sending" })
  })
  it("refuses a stale press even if the new form has identical options", async () => {
    await open([conversation,whole])
    const old = shown()
    native.emit(batch([{ ...whole, rev: "2" }]))
    await store.answer(old, { answers: [{ questionId: "q", optionIds: ["one"] }] })
    expect(sent()).toEqual([])
  })
  it("requires the text choice and its words together", async () => {
    await open([conversation,req("q1",{ action, choices:[...field.options, {id:"type",label:"Other",acceptsText:true}] })])
    await store.answer(shown(), { choiceId: "one", text: "extra" })
    await store.answer(shown(), { choiceId: "type", text: "Main" })
    await store.answer(shown(), "type")
    expect(sent()).toHaveLength(0)
    void store.answer(shown(), { choiceId: "type", text: " next " })
    expect(sent()).toEqual([{ op: "answer", stream: "w1", requestId: "q1", requestRev: "1", choiceId: "type", text: " next " }])
  })
})

describe("an incomplete target can only be denied", () => {
  const choices = [
    { id: "deny", label: "Deny", role: "allow" as const },
    { id: "always", label: "Always allow", role: "other" as const },
    { id: "stop", label: "No", role: "deny" as const },
  ]
  const action = { kind: "question", subjectKind: "text", target: "part", source: "hook" as const }
  for (const change of [{source:"missing" as const}, {omittedBytes: 1}]) {
    it("uses the declared role even when the ID looks like a denial", async () => {
      await open([can[0], req("q1", { action: {...action, ...change}, choices })])
      expect(answerable(store.getSnapshot(), "q1")?.choices).toEqual(["stop"])
      await store.answer(shown(), "deny")
      await store.answer(shown(), "always")
      expect(sent()).toEqual([])
      void store.answer(shown(), "stop")
      expect(sent()).toHaveLength(1)
    })
  }
  it("cannot even deny a fully hidden target", async () => {
    await open([can[0], req("q1", { action: {...action, redacted:true, target:"[redacted]"}, choices })])
    expect(answerable(store.getSnapshot(), "q1")).toBeNull()
    await store.answer(shown(), "stop")
    expect(sent()).toEqual([])
  })
  it("leaves a partly hidden but uncut request available", async () => {
    await open([can[0], req("q1", { action: {...action, redacted:true, target:"send [redacted]"}, choices })])
    expect(answerable(store.getSnapshot(), "q1")?.choices).toEqual(["deny","always","stop"])
  })
})
