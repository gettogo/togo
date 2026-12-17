import { beforeEach, describe, expect, it } from "vitest";
import { FakeNative, flush, ManualTimers } from "./fake-native";
import { conv, msg, req, state } from "./rows";
import { createStore, rowKey, type Store } from "./store";

let native: FakeNative
let timers: ManualTimers
let store: Store

const copy = (entries: unknown[], rest: Record<string, unknown> = {}) => ({
  type: "copy", hostId: "h1", epoch: "e1", cursor: "k1", state: state(), part: 0, last: true,
  entries, drafts: [], ...rest,
}) as never
const batch = (rest: Record<string, unknown>) => ({
  type: "batch", cursor: "k2", part: 0, last: true, entries: [], drafts: [], remove: [], grow: [], ...rest,
}) as never
const ids = () => [...store.getSnapshot().rows.keys()].sort()

async function open(entries: unknown[] = [conv("c1"), msg("m1", "1")]) {
  store.start()
  native.answer("subscribe", { ok: true })
  await flush()
  native.emit(copy(entries))
  await flush()
}

beforeEach(() => {
  native = new FakeNative()
  timers = new ManualTimers()
  store = createStore(native, { timers, retry: { base: 100, max: 1_000, attempts: 3 } })
})

describe("subscribe", () => {
  it("buffers events until the reply names the stream", async () => {
    native.early = [{ type: "connection", state: state("connecting") }, copy([conv("c1")])]
    store.start()
    expect(store.getSnapshot().connection).toBeNull()
    expect(store.getSnapshot().rows.size).toBe(0)
    native.answer("subscribe", { ok: true })
    await flush()
    expect(store.getSnapshot().stream).toBe("w1")
    expect(store.getSnapshot().sync).toBe("live")
    expect(ids()).toEqual([rowKey("conversation", "c1")])
    expect(native.acks()).toEqual([1, 2])
  })

  it("ignores events of another stream", async () => {
    await open()
    native.emit(batch({ entries: [conv("c2")] }), { stream: "w9", seq: 2 })
    await flush()
    expect(ids()).toHaveLength(2)
    expect(native.streams).toBe(1)
  })

  it("acknowledges each staged part and control event", async () => {
    await open()
    native.emit({ type: "connection", state: state("offline") })
    native.emit(batch({ part: 0, last: false }))
    native.emit(batch({ part: 1, last: true }))
    await flush()
    expect(native.acks()).toEqual([1, 2, 3, 4])
  })
})

describe("parts", () => {
  it("publishes a copy once, on its last part", async () => {
    store.start()
    native.answer("subscribe", { ok: true })
    await flush()
    let published = 0
    store.subscribe(() => published++)
    native.emit(copy([conv("c1")], { part: 0, last: false }))
    native.emit(copy([conv("c2")], { part: 1, last: false }))
    expect(store.getSnapshot().rows.size).toBe(0)
    expect(published).toBe(0)
    native.emit(copy([conv("c3")], { part: 2, last: true }))
    expect(published).toBe(1)
    expect(store.getSnapshot().rows.size).toBe(3)
  })

  it("treats a part out of order as a break and subscribes anew", async () => {
    await open()
    native.emit(batch({ part: 1, last: true, entries: [conv("c9")] }))
    await flush()
    expect(native.streams).toBe(2)
    expect(ids()).not.toContain(rowKey("conversation", "c9"))
  })
})

describe("batches", () => {
  it("replaces whole rows by kind and id and removes keys", async () => {
    await open([conv("c1"), msg("m1", "1"), msg("m2", "2")])
    native.emit(batch({
      entries: [msg("m1", "1", { body: "new", rev: "2" }), conv("m1")],
      remove: [{ kind: "message", id: "m2" }],
    }))
    const s = store.getSnapshot()
    expect(s.rows.get(rowKey("message", "m1"))).toMatchObject({ body: "new", rev: "2" })
    expect(s.rows.get(rowKey("conversation", "m1"))).toBeDefined()
    expect(s.rows.has(rowKey("message", "m2"))).toBe(false)
    expect(s.cursor).toBe("k2")
  })

  it("replaces a row by an unreadable placeholder and marks a missing key incomplete", async () => {
    await open([conv("c1"), req("q1")])
    native.emit(batch({ entries: [{ kind: "request", id: "q1", rev: "2", choices: null }, { kind: "unreadable", key: null }] }))
    const s = store.getSnapshot()
    expect(s.rows.get(rowKey("request", "q1"))).toEqual({ kind: "unreadable", key: { kind: "request", id: "q1" } })
    expect(s.incomplete).toBe(true)
  })

  it("keeps the old snapshot object untouched", async () => {
    await open()
    const before = store.getSnapshot()
    native.emit(batch({ entries: [conv("c2")] }))
    expect(before.rows.size).toBe(2)
    expect(store.getSnapshot()).not.toBe(before)
    expect(Object.isFrozen(store.getSnapshot())).toBe(true)
  })
})

describe("recovery", () => {
  it("subscribes anew on a sequence gap and shows the old picture until the new copy is complete", async () => {
    await open()
    native.emit(batch({ entries: [conv("c2")] }), { seq: 5 })
    await flush()
    expect(native.streams).toBe(2)
    expect(store.getSnapshot().sync).toBe("resyncing")
    expect(ids()).toHaveLength(2)
    native.answer("subscribe", { ok: true })
    await flush()
    native.emit(copy([conv("c3")], { part: 0, last: false }))
    expect(ids()).toHaveLength(2)
    native.emit(copy([], { part: 1, last: true }))
    expect(ids()).toEqual([rowKey("conversation", "c3")])
    expect(store.getSnapshot().sync).toBe("live")
  })

  it("keeps the picture on lag and refresh resets", async () => {
    for (const reason of ["lag", "refresh"] as const) {
      native = new FakeNative()
      store = createStore(native, { timers })
      await open()
      native.emit({ type: "reset", reason })
      await flush()
      expect(native.streams).toBe(2)
      expect(ids()).toHaveLength(2)
    }
  })

  it("clears everything at once on scope loss", async () => {
    await open()
    store.editDraft("c1", "unsent")
    native.emit({ type: "reset", reason: "scope" })
    const s = store.getSnapshot()
    expect(s.rows.size).toBe(0)
    expect(s.drafts.size).toBe(0)
    expect(s.history.size).toBe(0)
    expect(native.streams).toBe(2)
  })

  it("isolates history and bodies on an epoch reset", async () => {
    await open()
    store.loadOlder("c1")
    native.answer("older", { items: [msg("m0", "0001")] })
    await flush()
    expect(store.getSnapshot().history.get("c1")?.entries.size).toBe(1)
    native.emit({ type: "reset", reason: "epoch" })
    expect(store.getSnapshot().history.size).toBe(0)
  })

  it("discards staged parts on a reset", async () => {
    await open()
    native.emit(batch({ part: 0, last: false, entries: [conv("c7")] }))
    native.emit({ type: "reset", reason: "lag" })
    native.answer("subscribe", { ok: true })
    await flush()
    native.emit(batch({ part: 1, last: true }), { seq: 1 })
    await flush()
    expect(ids()).not.toContain(rowKey("conversation", "c7"))
  })

  it("treats a rejected call as a broken channel and retries with a bounded pause", async () => {
    await open()
    native.autoAck = false
    native.emit({ type: "connection", state: state() })
    native.fail("ack")
    await flush()
    expect(native.streams).toBe(1)
    timers.advance(99)
    expect(native.streams).toBe(1)
    timers.advance(1)
    expect(native.streams).toBe(2)
    expect(ids()).toHaveLength(2)
    native.fail("subscribe")
    await flush()
    timers.advance(200)
    expect(native.streams).toBe(3)
    native.fail("subscribe")
    await flush()
    timers.advance(400)
    native.fail("subscribe")
    await flush()
    timers.advance(10_000)
    expect(native.streams).toBe(4)
    expect(store.getSnapshot().sync).toBe("broken")
    expect(ids()).toHaveLength(2)
    store.retry()
    expect(native.streams).toBe(5)
  })

  it("stops reads on a helper change and keeps the known copy offline", async () => {
    await open()
    native.emit({ type: "helperChange", knownHostId: "h1", newHostId: "h2", encounter: "x" })
    const s = store.getSnapshot()
    expect(s.sync).toBe("stopped")
    expect(s.helperChange).toEqual({ knownHostId: "h1", newHostId: "h2", encounter: "x" })
    store.loadOlder("c1")
    store.loadBody("m1")
    native.emit(batch({ entries: [conv("c5")] }))
    await flush()
    expect(native.open("older")).toEqual([])
    expect(native.open("body")).toEqual([])
    expect(ids()).toHaveLength(2)
    expect(native.acks()).toEqual([1, 2, 3])
  })

  it("ends cleanly", async () => {
    await open()
    store.stop()
    native.emit(batch({ entries: [conv("c5")] }))
    expect(ids()).toHaveLength(2)
  })
})
