// Drafts in two windows at random, against one native store: typing, saves
// on the clock, conflicts resolved either way, lag resets, reconnects, helper
// changes, late replies and closing at any moment. The rules checked:
// no write goes out over a conflict unless Keep mine was chosen just then,
// nothing is written that was not typed in that window, nothing is written
// after a window closed, and a closing resolves early only when every text
// is acknowledged as it stands; at the deadline it names what is unsaved.

import { describe, expect, it } from "vitest";
import type { Port } from "../seam/port";
import type { Local } from "../seam/types";
import { FakeNative, flush, ManualTimers } from "./fake-native";
import { conv, state } from "./rows";
import { createStore, type Store } from "./store";

function random(seed: number): (n: number) => number {
  let a = seed >>> 0
  return (n) => {
    a = (a + 0x6d2b79f5) >>> 0
    let t = Math.imul(a ^ (a >>> 15), a | 1)
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61)
    return Math.floor((((t ^ (t >>> 14)) >>> 0) / 4294967296) * n)
  }
}

const CONVS = ["c0", "c1", "c2"]

type Win = {
  name: string
  native: FakeNative
  store: Store
  timers: ManualTimers
  typed: Set<string>
  // Conversations where Keep mine was just chosen: one write over a conflict each.
  kept: Set<string>
  closed: boolean
  closing: { started: number, result: string[] | null } | null
}

type Stats = { writes: number, conflicts: number, closes: number, early: number, late: number, keeps: number }

async function trial(seed: number, stats: Stats): Promise<void> {
  const r = random(seed)
  const drafts = new Map<string, Local>()
  // Every version the native side ever acknowledged.
  const acknowledged = new Set<string>()
  let revs = 0
  const remember = (l: Local) => { acknowledged.add(JSON.stringify(l)); return l }
  // Checks run inside the store's own calls, so failures are collected
  // here rather than thrown where the store would catch them.
  const problems: string[] = []
  const check = (ok: boolean, what: string) => { if (!ok) problems.push(`step ${step}: ${what}`) }
  let step = 0

  function open(name: string): Win {
    const native = new FakeNative()
    const timers = new ManualTimers()
    const w = {} as Win
    // Checks each write at the moment it leaves the window.
    const port: Port = {
      subscribe: (l) => native.subscribe(l),
      ack: (a) => native.ack(a),
      older: (a) => native.older(a),
      body: (a) => native.body(a),
      draft: (a) => {
        check(!w.closed, `${w.name} wrote after closing`)
        check(w.typed.has(a.text) || a.text === "", `${w.name} wrote text it did not type`)
        const d = w.store.getSnapshot().drafts.get(a.conversationId)
        if (d?.conflict) {
          check(w.kept.has(a.conversationId), `${w.name} wrote over a conflict without a choice`)
          w.kept.delete(a.conversationId)
        }
        stats.writes++
        return native.draft(a)
      },
    }
    const store = createStore(port, { timers, retry: { base: 10, max: 10, attempts: 1_000 } })
    Object.assign(w, { name, native, store, timers, typed: new Set(), kept: new Set(), closed: false, closing: null })
    store.start()
    return w
  }

  async function serveSubscribe(w: Win): Promise<void> {
    while (!w.closed && w.native.open("subscribe").length > 0) {
      w.native.answer("subscribe", { ok: true })
      await flush()
      w.native.emit({
        type: "copy", hostId: "h", epoch: "e", cursor: `k${revs}`, part: 0, last: true, state: state(),
        entries: CONVS.map((c) => conv(c)), drafts: [...drafts.values()],
      } as never)
      await flush()
    }
  }

  // Tells a following window about a version saved elsewhere.
  function notify(l: Local): void {
    for (const w of wins) {
      if (w.closed || w.native.open("subscribe").length > 0 || w.store.getSnapshot().sync !== "live") continue
      w.native.emit({ type: "batch", cursor: `k${revs}`, part: 0, last: true, entries: [], remove: [], grow: [], drafts: [l] } as never)
    }
  }

  async function serveDrafts(w: Win, some: boolean): Promise<void> {
    for (const ask of w.native.open("draft")) {
      if (ask.op !== "draft" || (some && r(2) === 0)) continue
      if (ask.stream !== w.native.stream) {
        // A late reply for an old stream; the window must not take it.
        stats.late++
        w.native.answerAsk(ask, { stream: ask.stream, saved: { conversationId: ask.conversationId, rev: "late", text: "LATE" } })
        continue
      }
      const current = drafts.get(ask.conversationId)
      if ((current?.rev ?? null) !== ask.base) {
        stats.conflicts++
        const shown = current ?? remember({ conversationId: ask.conversationId, rev: `d${++revs}`, text: "" })
        if (!current) drafts.set(ask.conversationId, shown)
        w.native.answerAsk(ask, { stream: ask.stream, error: "conflict", current: shown })
        continue
      }
      const saved = remember({ conversationId: ask.conversationId, rev: `d${++revs}`, text: ask.text })
      drafts.set(ask.conversationId, saved)
      w.native.answerAsk(ask, { stream: ask.stream, saved })
      notify(saved)
    }
    await flush()
  }

  const wins: Win[] = [open("A"), open("B")]
  for (const w of wins) await serveSubscribe(w)
  let words = 0

  for (; step < 60; step++) {
    const w = wins[r(2)]!
    const op = r(13)
    const c = CONVS[r(CONVS.length)]!
    if (w.closed) {
      // A closed window comes back as a new one.
      if (r(3) === 0) {
        const i = wins.indexOf(w)
        wins[i] = open(w.name)
        await serveSubscribe(wins[i]!)
      }
    } else if (op < 4) {
      const t = `${w.name}${++words}`
      const before = w.store.getSnapshot().drafts.get(c)
      w.typed.add(t)
      w.store.editDraft(c, t)
      // While closing, typing does not change what is being saved.
      if (w.closing) check(w.store.getSnapshot().drafts.get(c) === before, `${w.name} took typing while closing`)
    } else if (op < 6) {
      const d = w.store.getSnapshot().drafts.get(c)
      if (d?.conflict && !w.closing) {
        if (r(2) === 0) {
          w.kept.add(c)
          stats.keeps++
          void w.store.keepDraft(c).finally(() => w.kept.delete(c))
        } else w.store.discardDraft(c)
      }
    } else if (op < 7) {
      w.native.emit({ type: "reset", reason: "lag" })
    } else if (op < 8) {
      w.native.emit({ type: "connection", state: state("offline") })
      await flush()
      w.native.emit({ type: "connection", state: state() })
    } else if (op < 9 && !w.closing) {
      w.native.emit({ type: "helperChange", knownHostId: "h", newHostId: "other", encounter: "x" })
      if (r(2) === 0) w.native.emit({ type: "reset", reason: "refresh" })
    } else if (op < 10 && !w.closing) {
      stats.closes++
      const closing: Win["closing"] = { started: w.timers.now, result: null }
      w.closing = closing
      void w.store.flushDrafts().then((result) => {
        closing.result = result
        const s = w.store.getSnapshot()
        const open = [...s.drafts].filter(([, d]) => d.unsaved !== null || d.saving).map(([k]) => k).sort()
        // The result names exactly what is not saved.
        check(JSON.stringify([...result].sort()) === JSON.stringify(open), `${w.name} closing named ${result} not ${open}`)
        if (w.timers.now - closing.started < 2_000) {
          // Early: only texts held back by an open conflict may remain.
          stats.early++
          for (const k of result) check(s.drafts.get(k)?.conflict != null, `${w.name} closed early with ${k} unsaved`)
          // Everything shown was acknowledged by the native side.
          for (const d of s.drafts.values()) {
            if (d.saved && d.unsaved === null) check(acknowledged.has(JSON.stringify(d.saved)), `${w.name} shows an unacknowledged version`)
          }
        }
      })
    }
    // Time passes for both windows, and the native side answers some asks.
    const ms = r(700)
    for (const x of wins) if (!x.closed) x.timers.advance(ms)
    await flush()
    for (const x of wins) {
      if (x.closed) continue
      // A fresh copy can take a while, so closing meets resyncs too.
      if (r(3) > 0) await serveSubscribe(x)
      await serveDrafts(x, true)
      if (x.closing?.result) { x.store.stop(); x.closed = true }
    }
  }
  expect(problems).toEqual([])
}

describe("drafts in two windows", () => {
  it("never write over a conflict without a choice and close only when saved or out of time", async () => {
    const stats: Stats = { writes: 0, conflicts: 0, closes: 0, early: 0, late: 0, keeps: 0 }
    for (let seed = 1; seed <= 200; seed++) {
      try { await trial(seed, stats) } catch (e) { throw new Error(`seed ${seed}: ${(e as Error).message}`) }
    }
    expect(stats.writes).toBeGreaterThan(1_000)
    expect(stats.conflicts).toBeGreaterThan(100)
    expect(stats.closes).toBeGreaterThan(200)
    expect(stats.early).toBeGreaterThan(50)
    expect(stats.keeps).toBeGreaterThan(30)
  })
})
