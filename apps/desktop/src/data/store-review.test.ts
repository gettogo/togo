// Faults found in review, each reproduced first and kept as a test.

import { beforeEach, describe, expect, it } from "vitest";
import { toItems } from "../views/adapt";
import { FakeNative, flush, ManualTimers } from "./fake-native";
import { conv, msg, refMsg, state } from "./rows";
import { draft, line } from "./select";
import { createStore, type Store } from "./store";

let native: FakeNative
let timers: ManualTimers
let store: Store

const m = (n: number) => msg(`m${n}`, String(n))
const get = () => store.getSnapshot()
const ids = () => line(get(), "c1").entries.flatMap((e) => e.kind === "message" ? [e.message.id] : [])
const batch = (rest: Record<string, unknown>) => ({
  type: "batch", cursor: "q", part: 0, last: true, entries: [], drafts: [], remove: [], grow: [], ...rest,
}) as never

async function copy(entries: unknown[], epoch = "a", drafts: unknown[] = []) {
  native.answer("subscribe", { ok: true })
  await flush()
  native.emit({ type: "copy", cursor: "p", hostId: "h", epoch, state: state(), part: 0, last: true, entries, drafts } as never)
  await flush()
}

async function open(entries: unknown[], drafts: unknown[] = []) {
  store.start()
  await copy(entries, "a", drafts)
}

beforeEach(() => {
  native = new FakeNative()
  timers = new ManualTimers()
  store = createStore(native, { timers })
})

describe("1. an epoch reset", () => {
  it("clears at once and keeps a late save from the old epoch out of the new one", async () => {
    await open([conv("c1"), m(3)])
    store.editDraft("c1", "old")
    const saving = store.saveDraft("c1")
    native.emit({ type: "reset", reason: "epoch" })
    expect(get().rows.size).toBe(0)
    expect(draft(get(), "c1").text).toBe("")
    await copy([conv("c1")], "b")
    native.answer("draft", { saved: { conversationId: "c1", text: "old", rev: "r1" } }, "w1")
    await saving
    expect(get().epoch).toBe("b")
    expect(draft(get(), "c1")).toMatchObject({ text: "", saved: null })
  })

  it("holds edits made before the new copy and saves them once it is there", async () => {
    await open([conv("c1")])
    native.emit({ type: "reset", reason: "epoch" })
    store.editDraft("c1", "typed in between")
    await store.saveDraft("c1")
    expect(native.open("draft")).toEqual([])
    await copy([conv("c1")], "b")
    expect(native.open("draft")).toEqual([{ op: "draft", stream: "w2", conversationId: "c1", base: null, text: "typed in between" }])
  })
})

describe("2. a save in flight", () => {
  it("keeps an edit made during the save, even back to the old text", async () => {
    await open([conv("c1")])
    store.editDraft("c1", "one")
    const p = store.saveDraft("c1")
    store.editDraft("c1", "")
    native.answer("draft", { saved: { conversationId: "c1", rev: "r1", text: "one" } })
    await p
    expect(draft(get(), "c1")).toMatchObject({ text: "", dirty: true })
  })
})

describe("3. a conflict", () => {
  it("shows the newer version and takes what is shown", async () => {
    await open([conv("c1")])
    store.editDraft("c1", "mine")
    const b = store.saveDraft("c1")
    native.answer("draft", { error: "conflict", current: { conversationId: "c1", rev: "two", text: "second" } })
    await b
    native.emit(batch({ drafts: [{ conversationId: "c1", rev: "three", text: "third" }] }))
    expect(draft(get(), "c1").conflict?.text).toBe("third")
    store.discardDraft("c1")
    expect(draft(get(), "c1")).toMatchObject({ text: "third", dirty: false })
  })

  it("ends when the other version equals mine", async () => {
    await open([conv("c1")])
    store.editDraft("c1", "mine")
    const b = store.saveDraft("c1")
    native.answer("draft", { error: "conflict", current: { conversationId: "c1", rev: "two", text: "second" } })
    await b
    native.emit(batch({ drafts: [{ conversationId: "c1", rev: "three", text: "mine" }] }))
    expect(draft(get(), "c1")).toMatchObject({ text: "mine", dirty: false, conflict: null })
  })
})

describe("4. saving drafts", () => {
  it("saves each conversation on its own clock", async () => {
    await open([conv("c1"), conv("c2")])
    store.editDraft("c1", "first")
    timers.advance(300)
    store.editDraft("c2", "second")
    timers.advance(300)
    expect(native.open("draft").map((a) => a.op === "draft" && a.conversationId)).toEqual(["c1"])
    timers.advance(300)
    expect(native.open("draft").map((a) => a.op === "draft" && a.conversationId)).toEqual(["c1", "c2"])
  })

  it("flushes every unsaved draft and waits at most two seconds", async () => {
    await open([conv("c1"), conv("c2")])
    store.editDraft("c1", "first")
    store.editDraft("c2", "second")
    let done = false
    void store.flushDrafts().then(() => { done = true })
    expect(native.open("draft")).toHaveLength(2)
    native.answer("draft", { saved: { conversationId: "c1", rev: "r1", text: "first" } })
    await flush()
    expect(done).toBe(false)
    timers.advance(2_000)
    await flush()
    expect(done).toBe(true)
  })
})

describe("5. history next to an old live message", () => {
  it("pages back from the edge of the recent run", async () => {
    await open([conv("c1"), { ...m(1), state: "queued" }, ...Array.from({ length: 100 }, (_, i) => m(i + 101))])
    store.loadOlder("c1")
    expect(native.open("older")[0]).toMatchObject({ before: "m101" })
    native.answer("older", { items: [m(1), m(99), m(100)], next: "n" })
    await flush()
    expect(line(get(), "c1").entries.filter((e) => e.kind === "message")).toHaveLength(103)
  })
})

describe("6. a copy", () => {
  it("starts history again from the new copy", async () => {
    await open([conv("c1"), m(10)])
    store.loadOlder("c1")
    native.emit({ type: "reset", reason: "lag" })
    await copy([conv("c1"), m(11)])
    store.loadOlder("c1")
    expect(native.open("older").at(-1)).toMatchObject({ before: "m11", stream: "w2" })
  })

  it("forgets an empty history that said done", async () => {
    await open([conv("c1"), m(10)])
    store.loadOlder("c1")
    native.answer("older", { items: [] })
    await flush()
    native.emit({ type: "reset", reason: "lag" })
    await copy([conv("c1"), m(10)])
    store.loadOlder("c1")
    expect(native.open("older")).toHaveLength(1)
  })
})

describe("7. a refetch", () => {
  it("leaves out a message removed while its pages were being read", async () => {
    await open([conv("c1"), m(10)])
    store.loadOlder("c1")
    native.answer("older", { items: [m(7), m(8)] })
    await flush()
    native.emit({ type: "reset", reason: "lag" })
    await copy([conv("c1"), m(10)])
    native.answer("older", { items: [m(8)], next: "b" })
    await flush()
    native.emit(batch({ remove: [{ kind: "message", id: "m8" }] }))
    native.answer("older", { items: [m(7)] })
    await flush()
    expect([...get().history.get("c1")!.entries.keys()]).toEqual(["m7"])
  })
})

describe("history read again while offline", () => {
  it("keeps the old pages unchecked, reads again once following and never shows them as checked", async () => {
    await open([conv("c1"), m(10)])
    store.loadOlder("c1")
    native.answer("older", { items: [m(8), m(9)] })
    await flush()
    native.emit({ type: "reset", reason: "lag" })
    await copy([conv("c1"), m(10)])
    native.emit({ type: "connection", state: state("offline") })
    native.answer("older", { error: "offline" })
    await flush()
    expect(get().history.get("c1")).toMatchObject({ refreshing: true })
    expect(ids()).toEqual(["m8", "m9", "m10"])
    native.emit({ type: "connection", state: state() })
    native.answer("older", { items: [m(9)] })
    await flush()
    expect(get().history.get("c1")).toMatchObject({ refreshing: false, done: true })
    expect(ids()).toEqual(["m9", "m10"])
  })
})

describe("history read again while the helper is busy", () => {
  it("tries again a few times while following, then offers a read that works", async () => {
    await open([conv("c1"), m(10)])
    store.loadOlder("c1")
    native.answer("older", { items: [m(7), m(8)] })
    await flush()
    native.emit({ type: "reset", reason: "lag" })
    await copy([conv("c1"), m(10)])
    native.answer("older", { error: "busy" })
    await flush()
    expect(get().history.get("c1")).toMatchObject({ refreshing: true })
    timers.advance(1_000)
    expect(native.open("older")).toHaveLength(1)
    native.answer("older", { error: "busy" })
    await flush()
    timers.advance(2_000)
    native.answer("older", { error: "busy" })
    await flush()
    expect(get().history.get("c1")).toMatchObject({ refreshing: false, error: "busy" })
    expect(line(get(), "c1").canLoadOlder).toBe(true)
    store.loadOlder("c1")
    expect(native.open("older")).toEqual([{ op: "older", stream: "w2", conversationId: "c1", before: "m10" }])
    native.answer("older", { items: [m(8)] })
    await flush()
    expect(ids()).toEqual(["m8", "m10"])
  })
})

describe("8. a body read across a disconnect", () => {
  it("shows a failure, asks again once following and can be retried", async () => {
    await open([conv("c1"), refMsg("b", "4", "token")])
    store.loadBody("b")
    native.emit({ type: "connection", state: state("offline") })
    native.answer("body", { error: "stale" })
    await flush()
    expect(get().bodies.get("b")).toMatchObject({ state: "failed" })
    const items = toItems(line(get(), "c1").entries, "pi")
    expect(items[0]).toMatchObject({ kind: "text", failed: true })
    native.emit({ type: "connection", state: state() })
    expect(native.open("body")).toHaveLength(1)
    native.answer("body", { error: "busy" })
    await flush()
    store.loadBody("b")
    native.answer("body", { body: "hello", rev: "1" })
    await flush()
    expect(get().bodies.get("b")).toMatchObject({ state: "ready", text: "hello" })
  })
})

describe("no automatic write over a conflict", () => {
  const conflict = { error: "conflict", current: { conversationId: "c1", text: "other", rev: "r2" } }

  it("does not write mine again when closing while the save that conflicts is out", async () => {
    await open([conv("c1")])
    store.editDraft("c1", "mine")
    const p = store.saveDraft("c1")
    const exit = store.flushDrafts()
    native.answer("draft", conflict)
    await p
    await flush()
    expect(native.open("draft")).toEqual([])
    timers.advance(2_000)
    await exit
    expect(draft(get(), "c1")).toMatchObject({ text: "mine", conflict: { rev: "r2", text: "other" } })
  })

  it("does not write from the clock, a flush, a reconnect or a held edit while the conflict is open", async () => {
    await open([conv("c1")])
    store.editDraft("c1", "mine")
    void store.saveDraft("c1")
    native.answer("draft", conflict)
    await flush()
    store.editDraft("c1", "mine, changed")
    timers.advance(5_000)
    void store.flushDrafts()
    await store.saveDraft("c1")
    native.emit({ type: "reset", reason: "lag" })
    await copy([conv("c1")], "a", [{ conversationId: "c1", rev: "r2", text: "other" }])
    native.emit({ type: "connection", state: state() })
    timers.advance(5_000)
    await flush()
    expect(native.open("draft")).toEqual([])
    expect(draft(get(), "c1")).toMatchObject({ text: "mine, changed", conflict: { rev: "r2" } })
  })

  it("does not write a reply's leftover edit when that reply brought a conflict", async () => {
    await open([conv("c1")])
    store.editDraft("c1", "mine")
    void store.saveDraft("c1")
    store.editDraft("c1", "mine and more")
    native.answer("draft", conflict)
    await flush()
    timers.advance(5_000)
    await flush()
    expect(native.open("draft")).toEqual([])
  })

  it("writes mine once when Keep mine is chosen, against the version shown", async () => {
    await open([conv("c1")])
    store.editDraft("c1", "mine")
    void store.saveDraft("c1")
    native.answer("draft", conflict)
    await flush()
    const kept = store.keepDraft("c1")
    expect(native.open("draft")).toEqual([{ op: "draft", stream: "w1", conversationId: "c1", base: "r2", text: "mine" }])
    native.answer("draft", { saved: { conversationId: "c1", rev: "r3", text: "mine" } })
    await kept
    expect(draft(get(), "c1")).toMatchObject({ text: "mine", dirty: false, conflict: null })
  })

  it("drops a Keep mine that waited on a save from another scope", async () => {
    await open([conv("c1")])
    store.editDraft("c1", "mine")
    void store.saveDraft("c1")
    native.answer("draft", conflict)
    await flush()
    native.emit({ type: "reset", reason: "scope" })
    await store.keepDraft("c1")
    await copy([conv("c1")], "b")
    await flush()
    expect(native.open("draft")).toEqual([])
  })
})

describe("closing", () => {
  it("stops editing before the closing save and saves the text as it stood", async () => {
    await open([conv("c1")])
    store.editDraft("c1", "abc")
    const exit = store.flushDrafts()
    expect(get().closing).toBe(true)
    store.editDraft("c1", "abcd")
    expect(draft(get(), "c1").text).toBe("abc")
    native.answer("draft", { saved: { conversationId: "c1", rev: "r1", text: "abc" } })
    expect(await exit).toEqual([])
    expect(draft(get(), "c1")).toMatchObject({ text: "abc", dirty: false })
    store.cancelClosing()
    store.editDraft("c1", "abcd")
    expect(draft(get(), "c1").text).toBe("abcd")
  })

  it("names what is still unsaved when the time is up", async () => {
    await open([conv("c1"), conv("c2")])
    store.editDraft("c1", "abc")
    store.editDraft("c2", "mine")
    void store.saveDraft("c2")
    native.answer("draft", { error: "conflict", current: { conversationId: "c2", rev: "r2", text: "other" } })
    await flush()
    const exit = store.flushDrafts()
    timers.advance(2_000)
    expect((await exit).sort()).toEqual(["c1", "c2"])
  })

  it("saves after a helper change, since drafts are kept on this computer", async () => {
    await open([conv("c1")])
    store.editDraft("c1", "abc")
    native.emit({ type: "helperChange", knownHostId: "h", newHostId: "new", encounter: "x" })
    void store.flushDrafts()
    expect(native.open("draft")).toHaveLength(1)
  })

  it("waits for the fresh copy during a resync and saves within two seconds", async () => {
    await open([conv("c1")])
    store.editDraft("c1", "abc")
    native.emit({ type: "reset", reason: "lag" })
    let done = false
    const exit = store.flushDrafts().then(() => { done = true })
    await flush()
    expect(done).toBe(false)
    await copy([conv("c1")])
    expect(native.open("draft")).toHaveLength(1)
    native.answer("draft", { saved: { conversationId: "c1", rev: "r1", text: "abc" } })
    await exit
    expect(draft(get(), "c1").dirty).toBe(false)
  })

  it("gives up after two seconds when no copy comes", async () => {
    await open([conv("c1")])
    store.editDraft("c1", "abc")
    native.emit({ type: "reset", reason: "lag" })
    let done = false
    void store.flushDrafts().then(() => { done = true })
    await flush()
    expect(done).toBe(false)
    timers.advance(2_000)
    await flush()
    expect(done).toBe(true)
  })
})
