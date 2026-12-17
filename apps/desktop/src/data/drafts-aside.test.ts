// A conflict kept on this computer: the other text stays saved and mine is
// kept beside it as aside until a choice. Two windows on one native store.

import { describe, expect, it } from "vitest";
import type { Local } from "../seam/types";
import { FakeNative, flush, ManualTimers, nativeDraft } from "./fake-native";
import { conv, state } from "./rows";
import { draft } from "./select";
import { createStore, type Store } from "./store";

type Win = { native: FakeNative, store: Store, timers: ManualTimers }

function world(initial: Local[] = []) {
  const drafts = new Map(initial.map((l) => [l.conversationId, l]))
  let revs = 10
  const wins: Win[] = []

  async function open(): Promise<Win> {
    const native = new FakeNative()
    const timers = new ManualTimers()
    const store = createStore(native, { timers })
    const w = { native, store, timers }
    wins.push(w)
    store.start()
    native.answer("subscribe", { ok: true })
    await flush()
    native.emit({ type: "copy", hostId: "h", epoch: "e", cursor: "k", state: state(), part: 0, last: true, entries: [conv("c1")], drafts: [...drafts.values()] } as never)
    await flush()
    return w
  }

  // Answers one window's draft writes by the native rules; others hear of a
  // saved version only when told.
  async function serve(w: Win): Promise<Local[]> {
    const saved: Local[] = []
    for (const ask of w.native.open("draft")) {
      if (ask.op !== "draft") continue
      const answer = nativeDraft(drafts, ask, () => `r${++revs}`)
      if ("saved" in answer) saved.push(answer.saved)
      w.native.answerAsk(ask, { stream: ask.stream, ...answer } as never)
    }
    await flush()
    return saved
  }

  async function tell(w: Win, versions: Local[]): Promise<void> {
    w.native.emit({ type: "batch", cursor: "k", part: 0, last: true, entries: [], remove: [], grow: [], drafts: versions } as never)
    await flush()
  }

  async function tick(w: Win, ms = 0): Promise<void> {
    w.timers.advance(ms)
    await flush()
  }

  return { drafts, open, serve, tell, tick }
}

const other: Local = { conversationId: "c1", rev: "r1", text: "other" }
const writes = (w: Win) => w.native.asks.filter((a) => a.ask.op === "draft").map((a) => a.ask)

describe("a conflict kept beside the other text", () => {
  it("keeps mine as aside at once and counts as saved on closing", async () => {
    const x = world()
    const a = await x.open()
    x.drafts.set("c1", other)
    a.store.editDraft("c1", "mine")
    await x.tick(a, 600)
    await x.serve(a)
    await x.tick(a)
    expect(a.native.open("draft")).toEqual([{ op: "draft", stream: "w1", conversationId: "c1", base: "r1", text: "other", aside: "mine" }])
    await x.serve(a)
    expect(draft(a.store.getSnapshot(), "c1")).toMatchObject({ text: "mine", conflict: { text: "other", aside: "mine" } })
    expect(await a.store.flushDrafts()).toEqual([])
  })

  it("saves the aside again as mine is edited, and never a plain write over the pair", async () => {
    const x = world([{ ...other, aside: "mine" }])
    const a = await x.open()
    a.store.editDraft("c1", "mine, longer")
    await x.tick(a, 600)
    expect(a.native.open("draft")).toEqual([{ op: "draft", stream: "w1", conversationId: "c1", base: "r1", text: "other", aside: "mine, longer" }])
    await x.serve(a)
    a.store.editDraft("c1", "mine, longer still")
    await x.tick(a, 600)
    await x.serve(a)
    expect(x.drafts.get("c1")).toMatchObject({ text: "other", aside: "mine, longer still" })
    for (const w of writes(a)) expect(w).toMatchObject({ text: "other" })
  })

  it("opens both texts after a restart and writes nothing by itself", async () => {
    const x = world([{ ...other, aside: "mine" }])
    const a = await x.open()
    await x.tick(a, 5_000)
    expect(draft(a.store.getSnapshot(), "c1")).toMatchObject({ text: "mine", conflict: { text: "other", aside: "mine" } })
    expect(writes(a)).toEqual([])
    expect(await a.store.flushDrafts()).toEqual([])
  })

  it("writes the winner over the pair without aside, either way", async () => {
    for (const [choice, text] of [["mine", "mine"], ["theirs", "other"]] as const) {
      const x = world([{ ...other, aside: "mine" }])
      const a = await x.open()
      const p = choice === "mine" ? a.store.keepDraft("c1") : a.store.discardDraft("c1")
      expect(a.native.open("draft")).toEqual([{ op: "draft", stream: "w1", conversationId: "c1", base: "r1", text }])
      await x.serve(a)
      await p
      expect(x.drafts.get("c1")).toEqual({ conversationId: "c1", rev: "r11", text })
      expect(draft(a.store.getSnapshot(), "c1")).toMatchObject({ text, conflict: null, dirty: false })
    }
  })

  it("keeps what the other window typed when this one chooses", async () => {
    const x = world([{ ...other, aside: "mine" }])
    const a = await x.open()
    const b = await x.open()
    b.store.editDraft("c1", "typed in b")
    const chosen = a.store.keepDraft("c1")
    const saved = await x.serve(a)
    await chosen
    await x.tell(b, saved)
    expect(draft(b.store.getSnapshot(), "c1")).toMatchObject({ text: "typed in b", conflict: null })
    await x.tick(b, 600)
    await x.serve(b)
    await x.tick(b)
    await x.serve(b)
    expect(x.drafts.get("c1")).toMatchObject({ text: "mine", aside: "typed in b" })
    expect(draft(b.store.getSnapshot(), "c1")).toMatchObject({ text: "typed in b", conflict: { text: "mine", aside: "typed in b" } })
  })

  it("makes the losing window's text a third text that writes nothing, choices included", async () => {
    const x = world([{ ...other, aside: "mine" }])
    const a = await x.open()
    const b = await x.open()
    a.store.editDraft("c1", "edited in a")
    await x.tick(a, 600)
    const fromA = await x.serve(a)
    b.store.editDraft("c1", "edited in b")
    await x.tick(b, 600)
    await x.serve(b)
    expect(draft(b.store.getSnapshot(), "c1")).toMatchObject({ text: "edited in b", third: true, conflict: null, dirty: true })
    await x.tell(b, fromA)
    const before = writes(b).length
    // Keep mine twice and Use the other: no choice exists here, nothing is written.
    await b.store.keepDraft("c1")
    await b.store.keepDraft("c1")
    await b.store.discardDraft("c1")
    await x.tick(b, 5_000)
    expect(writes(b)).toHaveLength(before)
    expect(x.drafts.get("c1")).toMatchObject({ text: "other", aside: "edited in a" })
    expect(await b.store.flushDrafts()).toEqual(["c1"])
    b.store.cancelClosing()
    // Dropping it shows the stored pair as the ordinary conflict.
    b.store.showSavedDrafts("c1")
    expect(draft(b.store.getSnapshot(), "c1")).toMatchObject({
      text: "edited in a", third: false, kept: true, conflict: { rev: "r11", text: "other", aside: "edited in a" },
    })
    await x.tick(b, 5_000)
    expect(writes(b)).toHaveLength(before)
  })

  it("makes a third text of text typed before a pair it had not seen arrived", async () => {
    // a opened before the primary was saved, so its own save meets it as a conflict.
    const x = world()
    const a = await x.open()
    x.drafts.set("c1", other)
    const b = await x.open()
    b.store.editDraft("c1", "new-b")
    a.store.editDraft("c1", "new-a")
    await x.tick(a, 600)
    await x.serve(a)
    await x.tick(a)
    const pair = await x.serve(a)
    expect(pair[0]).toMatchObject({ text: "other", aside: "new-a" })
    await x.tell(b, pair)
    expect(draft(b.store.getSnapshot(), "c1")).toMatchObject({ text: "new-b", third: true, conflict: null })
    await b.store.keepDraft("c1")
    await x.tick(b, 5_000)
    expect(writes(b)).toEqual([])
    expect(x.drafts.get("c1")).toMatchObject({ aside: "new-a" })
  })

  it("binds a choice to the pair on screen, also behind a write still out", async () => {
    const x = world([{ ...other, aside: "mine" }])
    const a = await x.open()
    a.store.editDraft("c1", "mine, edited")
    await x.tick(a, 600)
    // The aside write is out; Keep mine waits behind it.
    const kept = a.store.keepDraft("c1")
    await x.serve(a)
    await kept
    await flush()
    // The pair changed under the press (a new revision), so nothing more went out.
    expect(writes(a)).toHaveLength(1)
    expect(draft(a.store.getSnapshot(), "c1")).toMatchObject({ kept: true, conflict: { rev: "r11", aside: "mine, edited" } })
  })

  it("still leaves another window's aside alone after a fresh copy", async () => {
    const x = world()
    const b = await x.open()
    // b has not seen the pair: its plain save meets it as a conflict.
    x.drafts.set("c1", { ...other, aside: "kept by a" })
    b.store.editDraft("c1", "typed in b")
    await x.tick(b, 600)
    await x.serve(b)
    const held = b.store.getSnapshot().drafts.get("c1")!
    expect(held).toMatchObject({ unsaved: "typed in b", third: true })
    b.native.emit({ type: "reset", reason: "lag" })
    b.native.answer("subscribe", { ok: true })
    await flush()
    b.native.emit({ type: "copy", hostId: "h", epoch: "e", cursor: "k", state: state(), part: 0, last: true, entries: [conv("c1")], drafts: [...x.drafts.values()] } as never)
    await flush()
    await x.tick(b, 5_000)
    expect(b.native.open("draft")).toEqual([])
    expect(draft(b.store.getSnapshot(), "c1")).toMatchObject({ text: "typed in b" })
    expect(x.drafts.get("c1")).toMatchObject({ aside: "kept by a" })
  })

  it("shows a refused aside that is too long and names it on closing", async () => {
    const x = world()
    const a = await x.open()
    x.drafts.set("c1", other)
    a.store.editDraft("c1", "x".repeat(70_000))
    await x.tick(a, 600)
    await x.serve(a)
    await x.tick(a)
    await x.serve(a)
    expect(draft(a.store.getSnapshot(), "c1")).toMatchObject({ error: "limit", conflict: { rev: "r1" } })
    const exit = a.store.flushDrafts()
    a.timers.advance(2_000)
    expect(await exit).toEqual(["c1"])
  })
})
