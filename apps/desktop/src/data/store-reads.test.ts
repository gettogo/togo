import { beforeEach, describe, expect, it } from "vitest";
import type { Message } from "../seam/records";
import { FakeNative, flush, ManualTimers } from "./fake-native";
import { conv, itemMsg, msg, refMsg } from "./rows";
import { createStore, rowKey, type Store } from "./store";
import { draft as draftOf, line } from "./select";

let native: FakeNative
let store: Store

const batch = (rest: Record<string, unknown>) => ({
  type: "batch", cursor: "k2", part: 0, last: true, entries: [], drafts: [], remove: [], grow: [], ...rest,
}) as never
const grow = (id: string, rev: string, from: number, text: string) => ({ key: { kind: "message", id }, rev, from, text })
const row = (id: string) => store.getSnapshot().rows.get(rowKey("message", id)) as Message

async function open(entries: unknown[], drafts: unknown[] = []) {
  store.start()
  native.answer("subscribe", { ok: true })
  await flush()
  native.emit({ type: "copy", hostId: "h1", epoch: "e1", cursor: "k1", state: { phase: "following", machine: "m", verifiedAt: null }, part: 0, last: true, entries, drafts } as never)
  await flush()
}

beforeEach(() => {
  native = new FakeNative()
  store = createStore(native, { timers: new ManualTimers() })
})

describe("growth", () => {
  it("appends when the base is complete and its UTF-16 length matches", async () => {
    await open([msg("m1", "1", { body: "Δ" })])
    native.emit(batch({ grow: [grow("m1", "2", 1, "a")] }))
    expect(row("m1")).toMatchObject({ body: "Δa", rev: "2" })
    expect(native.open("body")).toEqual([])
  })

  it("grows assistant and thinking text in an item", async () => {
    const item = { id: "i1", seq: 1, at: "2026-12-16T10:00:00Z", kind: "thinking", thinking: { text: "ab", partial: true } }
    await open([itemMsg("m1", "1", item)])
    native.emit(batch({ grow: [grow("m1", "2", 2, "c")] }))
    expect(row("m1").item).toMatchObject({ thinking: { text: "abc" } })
  })

  it("asks for the body by id and rev when the length does not match", async () => {
    await open([msg("m1", "1", { body: "abc" })])
    native.emit(batch({ grow: [grow("m1", "3", 5, "x")] }))
    expect(native.open("body")).toEqual([{ op: "body", stream: "w1", messageId: "m1", rev: "3" }])
    expect(line(store.getSnapshot(), "c1").entries[0]).toMatchObject({ text: { state: "loading" } })
    native.answer("body", { body: "abcdex", rev: "3" })
    await flush()
    expect(row("m1")).toMatchObject({ body: "abcdex", rev: "3" })
    expect(line(store.getSnapshot(), "c1").entries[0]).toMatchObject({ text: { state: "ready", text: "abcdex" } })
  })

  it("discards a body whose revision changed", async () => {
    await open([msg("m1", "1", { body: "abc" })])
    native.emit(batch({ grow: [grow("m1", "3", 9, "x")] }))
    native.emit(batch({ entries: [msg("m1", "1", { rev: "4", body: "final" })] }))
    native.answer("body", { body: "stale", rev: "3" })
    await flush()
    expect(row("m1")).toMatchObject({ body: "final", rev: "4" })
  })

  it("asks again when more growth arrives while a repair is pending", async () => {
    await open([msg("m1", "1", { body: "abc" })])
    native.emit(batch({ grow: [grow("m1", "3", 9, "x")] }))
    native.emit(batch({ grow: [grow("m1", "4", 10, "y")] }))
    expect(native.open("body").map((a) => a.op === "body" && a.rev)).toEqual(["3", "4"])
    native.answer("body", { body: "old", rev: "3" })
    native.answer("body", { body: "abc..xy", rev: "4" })
    await flush()
    expect(row("m1")).toMatchObject({ body: "abc..xy", rev: "4" })
  })

  it("reads a body by reference and refuses a stale reply after a resync", async () => {
    await open([refMsg("m1", "1", "r1")])
    store.loadBody("m1")
    expect(native.open("body")).toEqual([{ op: "body", stream: "w1", messageId: "m1", rev: "1" }])
    native.emit({ type: "reset", reason: "lag" })
    native.answer("body", { body: "from the old stream", rev: "1" }, "w1")
    await flush()
    expect(store.getSnapshot().bodies.get("m1")?.state).toBe("loading")
  })

  it("allows four reads at a time", async () => {
    await open([1, 2, 3, 4, 5, 6].map((n) => refMsg(`m${n}`, String(n), `r${n}`)))
    for (let n = 1; n <= 6; n++) store.loadBody(`m${n}`)
    expect(native.open("body")).toHaveLength(4)
    native.answer("body", { body: "one", rev: "1" })
    await flush()
    expect(native.open("body")).toHaveLength(4)
  })
})

describe("history", () => {
  const live = [conv("c1"), msg("m10", "10"), msg("m11", "11")]

  it("pages back from the earliest message and repeats the selection with next", async () => {
    await open(live)
    store.loadOlder("c1")
    expect(native.open("older")).toEqual([{ op: "older", stream: "w1", conversationId: "c1", before: "m10" }])
    native.answer("older", { items: [msg("m8", "8"), msg("m9", "9")], next: "p2" })
    await flush()
    store.loadOlder("c1")
    expect(native.open("older")).toEqual([{ op: "older", stream: "w1", conversationId: "c1", before: "m10", page: "p2" }])
    native.answer("older", { items: [msg("m7", "7")] })
    await flush()
    const h = store.getSnapshot().history.get("c1")!
    expect(h.done).toBe(true)
    expect([...h.entries.keys()]).toEqual(["m8", "m9", "m7"])
    store.loadOlder("c1")
    expect(native.open("older")).toEqual([])
  })

  it("keeps pages apart from the live set; live changes and removals win", async () => {
    await open(live)
    store.loadOlder("c1")
    native.answer("older", { items: [msg("m9", "9", { body: "old" }), msg("m11", "11", { body: "stale copy" })], next: "p2" })
    await flush()
    expect(store.getSnapshot().rows.has(rowKey("message", "m9"))).toBe(false)
    native.emit(batch({ entries: [msg("m9", "9", { body: "edited", rev: "2" })] }))
    let l = line(store.getSnapshot(), "c1")
    expect(l.entries.map((e) => e.kind === "message" && e.message.body)).toEqual(["edited", "text m10", "text m11"])
    native.emit(batch({ remove: [{ kind: "message", id: "m9" }] }))
    l = line(store.getSnapshot(), "c1")
    expect(l.entries.map((e) => e.kind === "message" && e.message.id)).toEqual(["m10", "m11"])
  })

  it("orders positions as integers beyond the float range", async () => {
    await open([conv("c1"), msg("a", "9007199254740993"), msg("b", "9007199254740992"), msg("c", "0000000000000000010")])
    const order = line(store.getSnapshot(), "c1").entries.map((e) => e.kind === "message" && e.message.id)
    expect(order).toEqual(["c", "b", "a"])
  })
})

describe("drafts", () => {
  it("saves against the known revision and keeps unsaved text on conflict", async () => {
    await open([conv("c1")], [{ conversationId: "c1", rev: "d1", text: "first" }])
    store.editDraft("c1", "mine")
    expect(draftOf(store.getSnapshot(), "c1")).toMatchObject({ text: "mine", dirty: true })
    const saving = store.saveDraft("c1")
    expect(native.open("draft")).toEqual([{ op: "draft", stream: "w1", conversationId: "c1", base: "d1", text: "mine" }])
    native.answer("draft", { error: "conflict", current: { conversationId: "c1", rev: "d2", text: "theirs" } })
    await saving
    const d = draftOf(store.getSnapshot(), "c1")
    expect(d).toMatchObject({ text: "mine", dirty: true, conflict: { rev: "d2", text: "theirs" }, saved: { rev: "d2" } })
    const again = store.saveDraft("c1")
    native.answer("draft", (a) => ({ stream: "w1", saved: { conversationId: "c1", rev: "d3", text: a.op === "draft" ? a.text : "" } }))
    await again
    expect(native.asks.filter((a) => a.ask.op === "draft").at(-1)!.ask).toMatchObject({ base: "d2" })
    expect(draftOf(store.getSnapshot(), "c1")).toMatchObject({ text: "mine", dirty: false, conflict: null })
  })

  it("clears with empty text and keeps the revision as the next base", async () => {
    await open([conv("c1")], [{ conversationId: "c1", rev: "d1", text: "first" }])
    store.editDraft("c1", "")
    const p = store.saveDraft("c1")
    native.answer("draft", { saved: { conversationId: "c1", rev: "d2", text: "" } })
    await p
    expect(draftOf(store.getSnapshot(), "c1")).toMatchObject({ text: "", saved: { rev: "d2" }, dirty: false })
    store.editDraft("c1", "next")
    void store.saveDraft("c1")
    expect(native.open("draft")[0]).toMatchObject({ base: "d2" })
  })

  it("keeps typing done while a save is in flight", async () => {
    await open([conv("c1")])
    store.editDraft("c1", "one")
    const p = store.saveDraft("c1")
    store.editDraft("c1", "one two")
    native.answer("draft", { saved: { conversationId: "c1", rev: "d1", text: "one" } })
    await p
    expect(draftOf(store.getSnapshot(), "c1")).toMatchObject({ text: "one two", dirty: true })
  })

  it("reports a conflict when another window saved while typing here", async () => {
    await open([conv("c1")], [{ conversationId: "c1", rev: "d1", text: "first" }])
    store.editDraft("c1", "mine")
    native.emit(batch({ drafts: [{ conversationId: "c1", rev: "d2", text: "theirs" }] }))
    expect(draftOf(store.getSnapshot(), "c1")).toMatchObject({ text: "mine", saved: { rev: "d2" } })
    void store.saveDraft("c1")
    expect(native.open("draft")[0]).toMatchObject({ base: "d1", text: "mine" })
  })

  it("takes drafts saved by another window", async () => {
    await open([conv("c1")])
    native.emit(batch({ drafts: [{ conversationId: "c1", rev: "d5", text: "from elsewhere" }] }))
    expect(draftOf(store.getSnapshot(), "c1")).toMatchObject({ text: "from elsewhere", dirty: false })
    expect(store.getSnapshot().cursor).toBe("k2")
  })
})
