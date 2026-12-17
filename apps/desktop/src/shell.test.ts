import { beforeEach, describe, expect, it } from "vitest";
import { FakeNative, flush, ManualTimers } from "./data/fake-native";
import { conv, state } from "./data/rows";
import { createStore, type Store } from "./data/store";
import { listenToShell } from "./shell";

let native: FakeNative
let store: Store
let target: EventTarget

beforeEach(async () => {
  native = new FakeNative()
  store = createStore(native, { timers: new ManualTimers() })
  target = new EventTarget()
  globalThis.togoSaving = undefined
  store.start()
  native.answer("subscribe", { ok: true })
  await flush()
  native.emit({ type: "copy", cursor: "p", hostId: "h", epoch: "a", state: state(), part: 0, last: true, entries: [conv("c1")], drafts: [] } as never)
  await flush()
})

describe("closing", () => {
  it("saves text typed just before quit and holds the shell until the reply", async () => {
    const stop = listenToShell(store, target)
    // The last keystroke, with no typing pause left before the quit.
    store.editDraft("c1", "typed just before quit")
    target.dispatchEvent(new Event("togo:closing"))
    expect(globalThis.togoSaving).toBe(true)
    await flush()
    expect(native.open("draft")).toEqual([{ op: "draft", stream: "w1", conversationId: "c1", base: null, text: "typed just before quit" }])
    expect(globalThis.togoSaving).toBe(true)
    native.answer("draft", { saved: { conversationId: "c1", text: "typed just before quit", rev: "r1" } }, "w1")
    await flush()
    expect(globalThis.togoSaving).toBe(false)
    expect(globalThis.togoUnsaved).toEqual([])
    stop()
  })

  it("keeps typing out while closing, and lets it back in when closing is called off", async () => {
    listenToShell(store, target)
    store.editDraft("c1", "abc")
    target.dispatchEvent(new Event("togo:closing"))
    store.editDraft("c1", "abcd")
    native.answer("draft", { saved: { conversationId: "c1", text: "abc", rev: "r1" } }, "w1")
    await flush()
    expect(globalThis.togoSaving).toBe(false)
    expect(globalThis.togoUnsaved).toEqual([])
    expect(store.getSnapshot().drafts.get("c1")).toMatchObject({ unsaved: null, saved: { text: "abc" } })
    target.dispatchEvent(new Event("togo:closing-cancelled"))
    store.editDraft("c1", "abcd")
    expect(store.getSnapshot().drafts.get("c1")?.unsaved).toBe("abcd")
  })

  it("lets the shell go at once when nothing is unsaved", async () => {
    listenToShell(store, target)
    target.dispatchEvent(new Event("togo:closing"))
    await flush()
    expect(native.open("draft")).toEqual([])
    expect(globalThis.togoSaving).toBe(false)
  })
})
