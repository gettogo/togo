import { beforeEach, describe, expect, it } from "vitest";
import type { Ask } from "../seam/types";
import { FakeNative, flush, ManualTimers } from "./fake-native";
import { change, conv, state } from "./rows";
import { changeFor } from "./select";
import { createStore, type Store } from "./store";

let native: FakeNative
let store: Store
let timers: ManualTimers

const copy = (entries: unknown[], st = state()) => ({
  type: "copy", hostId: "h1", epoch: "e1", cursor: "k1", state: st, part: 0, last: true, entries, drafts: [],
}) as never
const batch = (entries: unknown[], remove: unknown[] = []) => ({
  type: "batch", cursor: "k2", part: 0, last: true, entries, drafts: [], remove, grow: [],
}) as never
const TEXT = "diff --git a/a.ts b/a.ts\nindex 1..2 100644\n--- a/a.ts\n+++ b/a.ts\n@@ -1,2 +1,2 @@\n one\n-two\n+three\n"
const rows = [conv("c1"), change("d1", "src/a.ts")]
const asked = () => native.asks.filter((a) => a.ask.op === "patch").map((a) => a.ask)
const entry = () => store.getSnapshot().patches.get("d1")
const lines = (rev = "1") => ({ body: TEXT, rev })

async function open(entries: unknown[] = rows, st = state()) {
  store.start()
  native.reply("subscribe", { ok: true })
  await flush()
  native.emit(copy(entries, st))
  await flush()
}

// The stream is replaced by a new one that brings the same records.
async function reconnect(entries: unknown[] = rows) {
  native.emit({ type: "reset", reason: "lag" })
  await flush()
  native.reply("subscribe", { ok: true })
  await flush()
  native.emit(copy(entries))
  await flush()
}

beforeEach(() => {
  native = new FakeNative()
  timers = new ManualTimers()
  store = createStore(native, { timers, retry: { base: 100, max: 1_000, attempts: 3 } })
})

describe("a change's lines", () => {
  it("are asked for once, naming the stream, the change and its revision", async () => {
    await open()
    store.loadPatch("d1")
    store.loadPatch("d1")
    expect(asked()).toEqual([{ op: "patch", stream: "w1", changeId: "d1", rev: "1" }])
    expect(entry()).toEqual({ rev: "1", state: "reading" })
    native.reply("patch", lines())
    await flush()
    const e = entry()
    expect(e?.state === "ready" && e.file).toMatchObject({ path: "a.ts", add: 1, del: 1 })
    store.loadPatch("d1")
    expect(asked()).toHaveLength(1)
  })

  it("are not asked for a record that is no change", async () => {
    await open()
    store.loadPatch("c1")
    store.loadPatch("nothing")
    expect(asked()).toEqual([])
    expect(store.getSnapshot().patches.size).toBe(0)
  })

  it("give no file when the text holds none, or more than one", async () => {
    await open([...rows, change("d2", "src/b.ts")])
    store.loadPatch("d1")
    store.loadPatch("d2")
    native.reply("patch", { body: "nothing a reader of patches knows\n", rev: "1" })
    native.reply("patch", { body: TEXT + TEXT.replaceAll("a.ts", "b.ts"), rev: "1" })
    await flush()
    expect(entry()).toEqual({ rev: "1", state: "ready", file: null })
    expect(store.getSnapshot().patches.get("d2")).toEqual({ rev: "1", state: "ready", file: null })
  })

  it("wait for the copy when asked for before one is followed", async () => {
    await open(rows)
    native.emit({ type: "reset", reason: "lag" })
    await flush()
    store.loadPatch("d1")
    expect(asked()).toEqual([])
    native.reply("subscribe", { ok: true })
    await flush()
    native.emit(copy(rows))
    await flush()
    expect(asked()).toEqual([{ op: "patch", stream: "w2", changeId: "d1", rev: "1" }])
  })
})

describe("a reply that comes late", () => {
  it("is dropped when the change shows another revision, which is read in its place", async () => {
    await open()
    store.loadPatch("d1")
    const old = asked()[0]!
    native.emit(batch([change("d1", "src/a.ts", { rev: "2" })]))
    await flush()
    expect(asked()).toEqual([old, { op: "patch", stream: "w1", changeId: "d1", rev: "2" }])
    native.answerAsk(old, { stream: "w1", ...lines("1") })
    await flush()
    expect(entry()).toEqual({ rev: "2", state: "reading" })
    native.reply("patch", lines("2"))
    await flush()
    expect(entry()).toMatchObject({ rev: "2", state: "ready" })
  })

  it("is dropped after the scope was lost, also when the same change is read again", async () => {
    await open()
    store.loadPatch("d1")
    const old = asked()[0]!
    native.emit({ type: "reset", reason: "scope" })
    await flush()
    expect(store.getSnapshot().patches.size).toBe(0)
    native.reply("subscribe", { ok: true })
    await flush()
    native.emit(copy(rows))
    await flush()
    expect(asked()).toEqual([old])
    store.loadPatch("d1")
    native.answerAsk(old, { stream: "w1", body: "", rev: "1" })
    await flush()
    expect(entry()).toEqual({ rev: "1", state: "reading" })
    native.reply("patch", lines(), "w2")
    await flush()
    expect(entry()).toMatchObject({ state: "ready", file: { path: "a.ts" } })
  })

  it("is dropped when its stream is gone, and the lines are read on the new one", async () => {
    await open()
    store.loadPatch("d1")
    const old = asked()[0]!
    await reconnect()
    expect(asked()).toEqual([old])
    native.answerAsk(old, { stream: "w1", ...lines() })
    await flush()
    expect(asked()).toEqual([old, { op: "patch", stream: "w2", changeId: "d1", rev: "1" }])
    expect(entry()).toEqual({ rev: "1", state: "reading" })
  })

  it("is dropped when it names another revision than was asked for", async () => {
    await open()
    store.loadPatch("d1")
    native.reply("patch", lines("2"))
    await flush()
    expect(entry()).toEqual({ rev: "1", state: "failed" })
  })
})

describe("a read that was refused", () => {
  it("as stale leaves no entry, and a later open asks again", async () => {
    await open()
    store.loadPatch("d1")
    native.reply("patch", { error: "stale" })
    await flush()
    expect(entry()).toBeUndefined()
    // Other records moving on is no reason to ask at the refused revision.
    native.emit(batch([conv("c1", { rev: "2" })]))
    await flush()
    expect(asked()).toHaveLength(1)
    store.loadPatch("d1")
    expect(asked()).toHaveLength(2)
    expect(entry()).toEqual({ rev: "1", state: "reading" })
  })

  it("as stale is read by itself once the record shows the newer revision", async () => {
    await open()
    store.loadPatch("d1")
    native.reply("patch", { error: "stale" })
    await flush()
    native.emit(batch([change("d1", "src/a.ts", { rev: "2" })]))
    await flush()
    expect(asked().at(-1)).toEqual({ op: "patch", stream: "w1", changeId: "d1", rev: "2" })
  })

  for (const error of ["offline", "busy"] as const) {
    it(`as ${error} is marked failed and can be asked for again`, async () => {
      await open()
      store.loadPatch("d1")
      native.reply("patch", { error })
      await flush()
      expect(entry()).toEqual({ rev: "1", state: "failed" })
      store.loadPatch("d1")
      expect(asked()).toHaveLength(2)
      native.reply("patch", lines())
      await flush()
      expect(entry()).toMatchObject({ state: "ready" })
    })
  }

  it("as busy is asked for again after a pause, three times and no more", async () => {
    await open()
    store.loadPatch("d1")
    for (const [n, pause] of [[1, 1_000], [2, 2_000], [3, 3_000]] as const) {
      native.reply("patch", { error: "busy" })
      await flush()
      timers.advance(pause - 1)
      expect(asked()).toHaveLength(n)
      timers.advance(1)
      expect(asked()).toHaveLength(n + 1)
    }
    native.reply("patch", { error: "busy" })
    await flush()
    timers.advance(60_000)
    expect(asked()).toHaveLength(4)
    expect(entry()).toEqual({ rev: "1", state: "failed" })
  })

  it("is asked for again once the helper is followed again", async () => {
    await open()
    store.loadPatch("d1")
    native.reply("patch", { error: "offline" })
    await flush()
    native.emit({ type: "connection", state: state("offline") })
    native.emit({ type: "connection", state: state("following") })
    await flush()
    expect(asked()).toHaveLength(2)
    expect(entry()).toEqual({ rev: "1", state: "reading" })
  })

  it("by a broken bridge is marked failed", async () => {
    await open()
    store.loadPatch("d1")
    native.fail("patch")
    await flush()
    expect(entry()).toEqual({ rev: "1", state: "failed" })
    expect(store.getSnapshot().sync).toBe("live")
  })
})

describe("the entry of a change", () => {
  it("ends when the change is removed, and its reply is dropped", async () => {
    await open()
    store.loadPatch("d1")
    const old: Ask = asked()[0]!
    native.emit(batch([], [{ kind: "change", id: "d1" }]))
    await flush()
    expect(entry()).toBeUndefined()
    native.answerAsk(old, { stream: "w1", ...lines() })
    await flush()
    expect(entry()).toBeUndefined()
    expect(asked()).toHaveLength(1)
  })

  it("ends with the lines read once the change is removed", async () => {
    await open()
    store.loadPatch("d1")
    native.reply("patch", lines())
    await flush()
    native.emit(batch([], [{ kind: "change", id: "d1" }]))
    await flush()
    expect(store.getSnapshot().patches.size).toBe(0)
    expect(changeFor(store.getSnapshot(), "c1", "u1", "src/a.ts")).toBeUndefined()
  })

  it("outlasts a moment in which its record cannot be read", async () => {
    await open()
    store.loadPatch("d1")
    native.reply("patch", lines())
    await flush()
    native.emit(batch([{ kind: "unreadable", key: { kind: "change", id: "d1" } }]))
    await flush()
    expect(entry()).toMatchObject({ rev: "1", state: "ready" })
    expect(changeFor(store.getSnapshot(), "c1", "u1", "src/a.ts")).toBeUndefined()
    native.emit(batch([change("d1", "src/a.ts")]))
    await flush()
    expect(entry()).toMatchObject({ rev: "1", state: "ready" })
    expect(asked()).toHaveLength(1)
  })

  it("is read again when its record comes back readable at another revision", async () => {
    await open()
    store.loadPatch("d1")
    native.reply("patch", lines())
    await flush()
    native.emit(batch([{ kind: "unreadable", key: { kind: "change", id: "d1" } }]))
    native.emit(batch([change("d1", "src/a.ts", { rev: "2" })]))
    await flush()
    expect(asked().at(-1)).toEqual({ op: "patch", stream: "w1", changeId: "d1", rev: "2" })
  })
})

describe("the change of a file", () => {
  it("is the one its run recorded under exactly that path", async () => {
    await open([conv("c1"), change("d1", "src/a.ts"), change("d2", "src/a.ts", { runId: "u2" }), change("d3", "src/a.ts", { conversationId: "c2" })])
    const s = store.getSnapshot()
    expect(changeFor(s, "c1", "u1", "src/a.ts")?.id).toBe("d1")
    expect(changeFor(s, "c1", "u2", "src/a.ts")?.id).toBe("d2")
    expect(changeFor(s, "c1", "u1", "a.ts")).toBeUndefined()
    expect(changeFor(s, "c1", "u1", "./src/a.ts")).toBeUndefined()
  })

  it("is refused as a record when a field is missing, empty or unknown", async () => {
    const whole = change("d1", "src/a.ts")
    const { patchRef: _, ...short } = whole
    await open([conv("c1"), short, { ...change("d2", "src/b.ts"), path: "" }, { ...change("d3", "src/c.ts"), text: "+line" }, change("d4", "src/d.ts")])
    const s = store.getSnapshot()
    for (const id of ["d1", "d2", "d3"]) expect(s.rows.get(`change\u0000${id}`)).toEqual({ kind: "unreadable", key: { kind: "change", id } })
    expect(s.rows.get("change\u0000d4")).toEqual(change("d4", "src/d.ts"))
    store.loadPatch("d1")
    expect(asked()).toEqual([])
  })
})
