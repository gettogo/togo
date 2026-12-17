// History after a fresh copy, the reading anchor, the helper's return and
// draft conflicts with an empty current text.

import { beforeEach, describe, expect, it } from "vitest";
import { FakeNative, flush, ManualTimers } from "./fake-native";
import { conv, msg } from "./rows";
import { anchorFor, draft, line } from "./select";
import { createStore, type Store } from "./store";

let native: FakeNative
let store: Store

const copy = (entries: unknown[], drafts: unknown[] = []) => ({
  type: "copy", hostId: "h1", epoch: "e1", cursor: "k1", part: 0, last: true, entries, drafts,
  state: { phase: "following", machine: "m", verifiedAt: null },
}) as never
const batch = (rest: Record<string, unknown>) => ({
  type: "batch", cursor: "k2", part: 0, last: true, entries: [], drafts: [], remove: [], grow: [], ...rest,
}) as never
const live = [conv("c1"), msg("m10", "10"), msg("m11", "11")]
const ids = () => line(store.getSnapshot(), "c1").entries.flatMap((e) => e.kind === "message" ? [e.message.id] : [])

async function open(entries: unknown[] = live, drafts: unknown[] = []) {
  store.start()
  native.answer("subscribe", { ok: true })
  await flush()
  native.emit(copy(entries, drafts))
  await flush()
}

async function resync(entries: unknown[] = live) {
  native.emit({ type: "reset", reason: "lag" })
  native.answer("subscribe", { ok: true })
  await flush()
  native.emit(copy(entries))
  await flush()
}

// Two pages of history: m6..m9.
async function page() {
  store.loadOlder("c1")
  native.answer("older", { items: [msg("m8", "8"), msg("m9", "9")], next: "p2" })
  await flush()
  store.loadOlder("c1")
  native.answer("older", { items: [msg("m6", "6"), msg("m7", "7")], next: "p3" })
  await flush()
}

beforeEach(() => {
  native = new FakeNative()
  store = createStore(native, { timers: new ManualTimers() })
})

describe("history after a fresh copy", () => {
  it("reads again from the start with no old token and swaps only when as far back", async () => {
    await open()
    await page()
    await resync()
    expect(native.open("older")).toEqual([{ op: "older", stream: "w2", conversationId: "c1", before: "m10" }])
    expect(store.getSnapshot().history.get("c1")).toMatchObject({ refreshing: true })
    expect(ids()).toEqual(["m6", "m7", "m8", "m9", "m10", "m11"])
    expect(line(store.getSnapshot(), "c1").canLoadOlder).toBe(false)
    store.loadOlder("c1")
    expect(native.open("older")).toHaveLength(1)
    // m8 was removed while the window was away; the first new page lacks it.
    native.answer("older", { items: [msg("m7", "7"), msg("m9", "9")], next: "q2" })
    await flush()
    expect(ids()).toEqual(["m6", "m7", "m8", "m9", "m10", "m11"])
    expect(native.open("older")).toEqual([{ op: "older", stream: "w2", conversationId: "c1", before: "m10", page: "q2" }])
    native.answer("older", { items: [msg("m5", "5"), msg("m6", "6")], next: "q3" })
    await flush()
    expect(ids()).toEqual(["m5", "m6", "m7", "m9", "m10", "m11"])
    expect(store.getSnapshot().history.get("c1")).toMatchObject({ refreshing: false, next: "q3", anchor: "m10" })
    store.loadOlder("c1")
    expect(native.open("older")[0]).toMatchObject({ page: "q3" })
  })

  it("stops reading again at the bound", async () => {
    await open()
    store.loadOlder("c1")
    native.answer("older", { items: [msg("m9", "9")], next: "p2" })
    await flush()
    await resync()
    for (let i = 0; i < 40; i++) {
      native.answer("older", { items: [], next: `q${i}` })
      await flush()
    }
    expect(native.open("older")).toEqual([])
    expect(store.getSnapshot().history.get("c1")).toMatchObject({ refreshing: false, next: "q39" })
  })

  it("drops history that has nothing live to count back from", async () => {
    await open()
    await page()
    await resync([conv("c1")])
    expect(store.getSnapshot().history.get("c1")?.entries.size).toBe(0)
  })

  it("never brings back a message the live set removed", async () => {
    await open()
    native.emit(batch({ remove: [{ kind: "message", id: "m9" }] }))
    store.loadOlder("c1")
    native.answer("older", { items: [msg("m8", "8"), msg("m9", "9")] })
    await flush()
    expect(ids()).toEqual(["m8", "m10", "m11"])
  })

  it("keeps the reader on the anchor, else on the nearest later message", async () => {
    await open([conv("c1"), msg("m10", "10"), msg("m12", "12"), msg("m14", "14")])
    const l = line(store.getSnapshot(), "c1")
    expect(anchorFor(l, "m12", "12")).toBe("m12")
    expect(anchorFor(l, "m11", "11")).toBe("m12")
    expect(anchorFor(l, "m15", "15")).toBeNull()
  })
})

describe("helper change", () => {
  it("waits for a reset when the known host is back, then follows again", async () => {
    await open()
    native.emit({ type: "helperChange", knownHostId: "h1", newHostId: "h2", encounter: "x" })
    expect(store.getSnapshot().sync).toBe("stopped")
    await resync()
    const s = store.getSnapshot()
    expect(s).toMatchObject({ sync: "live", helperChange: null, stream: "w2" })
    store.loadOlder("c1")
    expect(native.open("older")).toHaveLength(1)
  })
})

describe("draft conflict", () => {
  it("keeps the text typed here when the current version is empty", async () => {
    await open([conv("c1")])
    store.editDraft("c1", "mine")
    const p = store.saveDraft("c1")
    expect(native.open("draft")[0]).toMatchObject({ base: null })
    native.answer("draft", { error: "conflict", current: { conversationId: "c1", rev: "d7", text: "" } })
    await p
    expect(draft(store.getSnapshot(), "c1")).toMatchObject({ text: "mine", dirty: true, conflict: { rev: "d7", text: "" } })
    void store.keepDraft("c1")
    expect(native.open("draft")[0]).toMatchObject({ base: "d7", text: "mine" })
  })
})
