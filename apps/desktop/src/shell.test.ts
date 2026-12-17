import { beforeEach, describe, expect, it } from "vitest";
import { FakeNative, flush, ManualTimers } from "./data/fake-native";
import { conv, state } from "./data/rows";
import { createStore, type Store } from "./data/store";
import { listenToShell } from "./shell";

let native: FakeNative
let store: Store
let target: EventTarget

const closing = (attempt?: unknown) =>
  target.dispatchEvent(new CustomEvent("togo:closing", { detail: attempt === undefined ? undefined : { attempt } }))
const cancelled = (attempt: number) =>
  target.dispatchEvent(new CustomEvent("togo:closing-cancelled", { detail: { attempt } }))
const saved = (text: string) =>
  native.answer("draft", { saved: { conversationId: "c1", text, rev: "r1" } }, "w1")

beforeEach(async () => {
  native = new FakeNative()
  store = createStore(native, { timers: new ManualTimers() })
  target = new EventTarget()
  globalThis.togoClosing = undefined
  store.start()
  native.answer("subscribe", { ok: true })
  await flush()
  native.emit({ type: "copy", cursor: "p", hostId: "h", epoch: "a", state: state(), part: 0, last: true, entries: [conv("c1")], drafts: [] } as never)
  await flush()
})

describe("closing", () => {
  it("saves text typed just before quit and proves it for that attempt only", async () => {
    const stop = listenToShell(store, target)
    // The last keystroke, with no typing pause left before the quit.
    store.editDraft("c1", "typed just before quit")
    closing(1)
    expect(globalThis.togoClosing).toEqual({ attempt: 1, saving: true })
    await flush()
    expect(native.open("draft")).toEqual([{ op: "draft", stream: "w1", conversationId: "c1", base: null, text: "typed just before quit" }])
    expect(globalThis.togoClosing).toEqual({ attempt: 1, saving: true })
    saved("typed just before quit")
    await flush()
    expect(globalThis.togoClosing).toEqual({ attempt: 1, saving: false, unsaved: [] })
    stop()
  })

  it("keeps typing out while closing, and lets it back in only for the same attempt", async () => {
    listenToShell(store, target)
    store.editDraft("c1", "abc")
    closing(4)
    store.editDraft("c1", "abcd")
    saved("abc")
    await flush()
    expect(globalThis.togoClosing).toEqual({ attempt: 4, saving: false, unsaved: [] })
    cancelled(3)
    store.editDraft("c1", "abcd")
    expect(store.getSnapshot().drafts.get("c1")?.unsaved).toBe(null)
    cancelled(4)
    expect(globalThis.togoClosing).toBeUndefined()
    store.editDraft("c1", "abcd")
    expect(store.getSnapshot().drafts.get("c1")?.unsaved).toBe("abcd")
  })

  it("runs one flush at a time and reports only the newest attempt", async () => {
    listenToShell(store, target)
    store.editDraft("c1", "one")
    closing(1)
    await flush()
    closing(2)
    await flush()
    // The second attempt waits for the first flush: still one save out.
    expect(native.open("draft")).toHaveLength(1)
    expect(globalThis.togoClosing).toEqual({ attempt: 2, saving: true })
    saved("one")
    // The first flush ends, then the second runs: more turns than one.
    await flush()
    await flush()
    expect(globalThis.togoClosing).toEqual({ attempt: 2, saving: false, unsaved: [] })
  })

  it("drops a late result after its attempt was called off", async () => {
    listenToShell(store, target)
    store.editDraft("c1", "late")
    closing(1)
    await flush()
    cancelled(1)
    saved("late")
    await flush()
    expect(globalThis.togoClosing).toBeUndefined()
  })

  it("does not start a waiting flush whose attempt was called off", async () => {
    listenToShell(store, target)
    store.editDraft("c1", "one")
    closing(1)
    await flush()
    cancelled(1)
    closing(2)
    cancelled(2)
    saved("one")
    await flush()
    await flush()
    // Nobody closes any more, so typing must be possible again.
    store.editDraft("c1", "one more")
    expect(store.getSnapshot().drafts.get("c1")?.unsaved).toBe("one more")
    expect(globalThis.togoClosing).toBeUndefined()
  })

  it("ignores a closing without a number, and proves at once when nothing is unsaved", async () => {
    listenToShell(store, target)
    closing()
    closing("7")
    expect(globalThis.togoClosing).toBeUndefined()
    closing(9)
    await flush()
    expect(native.open("draft")).toEqual([])
    expect(globalThis.togoClosing).toEqual({ attempt: 9, saving: false, unsaved: [] })
  })
})
