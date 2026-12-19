// Drafts in two windows at random, against one native store with its real
// rules: typing, saves on the clock, conflicts kept with an aside, choices
// either way, lag resets, reconnects, helper changes, late replies, closing
// at any moment and restarts. Checked as each write leaves a window: a plain
// write over a pair only as a choice made just then; an aside write only
// beside the pair shown, never over another window's aside it has not shown;
// no text that nobody typed; nothing after closing. A closing that ends
// early leaves only text whose aside was refused, and names exactly what is
// unsaved. A restart opens a kept pair with both texts.

import { describe, expect, it } from "vitest";
import { pending } from "./apply";
import type { Port } from "../seam/port";
import type { Local } from "../seam/types";
import { FakeNative, flush, ManualTimers, nativeDraft } from "./fake-native";
import { conv, state } from "./rows";
import { draft } from "./select";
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
  // Conversations where a choice was just made: one plain write over the pair each.
  chosen: Set<string>
  // Every aside this window has shown or written.
  asides: Set<string>
  closed: boolean
  closing: { started: number, result: string[] | null } | null
}

type Stats = {
  writes: number, conflicts: number, asides: number, refused: number, closes: number,
  early: number, late: number, choices: number, restarts: number, thirds: number,
}

async function trial(seed: number, stats: Stats): Promise<void> {
  const r = random(seed)
  const drafts = new Map<string, Local>()
  // Every version the native side ever acknowledged, and every text typed.
  const acknowledged = new Set<string>()
  const typed = new Set<string>([""])
  let revs = 0
  // Checks run inside the store's own calls, so failures are collected
  // here rather than thrown where the store would catch them.
  const problems: string[] = []
  let step = 0
  const check = (ok: boolean, what: string) => { if (!ok) problems.push(`step ${step}: ${what}`) }

  // What a window has had on screen: a third text alone; beside a conflict
  // the other text and mine; otherwise its text.
  function look(w: Win): void {
    for (const d of w.store.getSnapshot().drafts.values()) {
      if (d.third) { if (d.unsaved !== null) w.asides.add(d.unsaved); continue }
      if (d.conflict !== null) w.asides.add(d.conflict.text)
      const text = d.unsaved ?? d.saved?.text
      if (text !== undefined) w.asides.add(text)
    }
  }

  function open(name: string): Win {
    const native = new FakeNative()
    const timers = new ManualTimers()
    const w = {} as Win
    const port: Port = {
      subscribe: (l) => native.subscribe(l),
      ack: (a) => native.ack(a),
      older: (a) => native.older(a),
      body: (a) => native.body(a),
      patch: (a) => native.patch(a),
      answer: (a) => native.answer(a),
      draft: (a) => {
        check(!w.closed, `${w.name} wrote after closing`)
        look(w)
        const pair = w.store.getSnapshot().drafts.get(a.conversationId)?.conflict ?? null
        const stored = drafts.get(a.conversationId)
        if (a.aside !== undefined) {
          check(pair !== null && a.base === pair.rev && a.text === pair.text, `${w.name} wrote an aside beside a pair it does not show`)
          check(typed.has(a.aside), `${w.name} wrote an aside nobody typed`)
          void stored
          w.asides.add(a.aside)
        } else if (pair !== null) {
          check(w.chosen.has(a.conversationId), `${w.name} wrote over a conflict without a choice`)
          w.chosen.delete(a.conversationId)
        }
        check(typed.has(a.text) || acknowledged.has(a.text), `${w.name} wrote text nobody typed`)
        stats.writes++
        return native.draft(a)
      },
    }
    const store = createStore(port, { timers, retry: { base: 10, max: 10, attempts: 1_000 } })
    Object.assign(w, { name, native, store, timers, chosen: new Set(), asides: new Set(), closed: false, closing: null })
    store.start()
    return w
  }

  async function serveSubscribe(w: Win): Promise<void> {
    while (!w.closed && w.native.open("subscribe").length > 0) {
      w.native.reply("subscribe", { ok: true })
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
      const before = drafts.get(ask.conversationId)
      const answer = nativeDraft(drafts, ask, () => `d${++revs}`)
      if ("saved" in answer) {
        // No stored text disappears that the writing window has not had on screen.
        const now = [answer.saved.text, answer.saved.aside]
        for (const t of [before?.text, before?.aside]) {
          if (t !== undefined && t !== "" && !now.includes(t)) check(w.asides.has(t), `${w.name} replaced a stored text it has not shown`)
        }
        acknowledged.add(JSON.stringify(answer.saved)).add(answer.saved.text)
        if (answer.saved.aside !== undefined) stats.asides++
        w.native.answerAsk(ask, { stream: ask.stream, saved: answer.saved })
        notify(answer.saved)
      } else {
        if ("current" in answer) {
          stats.conflicts++
          acknowledged.add(JSON.stringify(answer.current)).add(answer.current.text)
        }
        w.native.answerAsk(ask, { stream: ask.stream, ...answer } as never)
      }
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
      // A closed window comes back as a new one and opens kept pairs with both texts.
      if (r(3) === 0) {
        const i = wins.indexOf(w)
        const next = open(w.name)
        wins[i] = next
        await serveSubscribe(next)
        stats.restarts++
        for (const [k, l] of drafts) {
          if (l.aside === undefined) continue
          const v = draft(next.store.getSnapshot(), k)
          check(v.text === l.aside && v.conflict?.text === l.text, `${next.name} restarted without both texts of ${k}`)
        }
      }
    } else if (op < 4) {
      const t = `${w.name}${++words}`
      const before = w.store.getSnapshot().drafts.get(c)
      look(w)
      typed.add(t)
      w.store.editDraft(c, t)
      // While closing, typing does not change what is being saved.
      if (w.closing) check(w.store.getSnapshot().drafts.get(c) === before, `${w.name} took typing while closing`)
    } else if (op < 6) {
      const d = w.store.getSnapshot().drafts.get(c)
      if (d?.third && !w.closing) {
        // A third text: pressing choices, twice too, writes nothing.
        const before = stats.writes
        void w.store.keepDraft(c)
        void w.store.keepDraft(c)
        void w.store.discardDraft(c)
        check(stats.writes === before, `${w.name} wrote from a third text`)
        stats.thirds++
        if (r(2) === 0) { look(w); w.store.showSavedDrafts(c) }
      } else if (d?.conflict && !w.closing) {
        stats.choices++
        w.chosen.add(c)
        const done = r(2) === 0 ? w.store.keepDraft(c) : w.store.discardDraft(c)
        void done.finally(() => w.chosen.delete(c))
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
        const open = [...s.drafts].filter(([, d]) => pending(d)).map(([k]) => k).sort()
        // The result names exactly what is not saved.
        check(JSON.stringify([...result].sort()) === JSON.stringify(open), `${w.name} closing named ${result} not ${open}`)
        if (w.timers.now - closing.started < 2_000) {
          // Early: only text whose aside could not be kept may remain.
          stats.early++
          for (const k of result) {
            const d = s.drafts.get(k)
            check(d?.third === true || (d?.conflict != null && d.error !== null), `${w.name} closed early with ${k} unsaved`)
            if (d?.third) stats.refused++
          }
          // Everything shown as saved was acknowledged by the native side.
          for (const d of s.drafts.values()) {
            if (d.saved && !pending(d)) check(acknowledged.has(JSON.stringify(d.saved)), `${w.name} shows an unacknowledged version`)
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
      look(x)
      await serveDrafts(x, true)
      if (x.closing?.result) { x.store.stop(); x.closed = true }
    }
  }
  if (problems.length > 0) throw new Error(problems.slice(0, 3).join("; "))
}

describe("drafts in two windows", () => {
  it("keep conflicts beside, write over a pair only by choice and close only when saved or out of time", async () => {
    const stats: Stats = { writes: 0, conflicts: 0, asides: 0, refused: 0, closes: 0, early: 0, late: 0, choices: 0, restarts: 0, thirds: 0 }
    for (let seed = 1; seed <= 200; seed++) {
      try { await trial(seed, stats) } catch (e) { throw new Error(`seed ${seed}: ${(e as Error).message}`) }
    }
    expect(stats.writes).toBeGreaterThan(1_000)
    expect(stats.conflicts).toBeGreaterThan(100)
    expect(stats.asides).toBeGreaterThan(100)
    expect(stats.closes).toBeGreaterThan(200)
    expect(stats.early).toBeGreaterThan(50)
    expect(stats.choices).toBeGreaterThan(30)
    expect(stats.restarts).toBeGreaterThan(30)
    expect(stats.thirds).toBeGreaterThan(10)
  })
})
