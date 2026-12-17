// Pure steps the store uses to apply what arrives.

import { isRow, recoverKey } from "../seam/records";
import type { Entry, Key, Local } from "../seam/types";
import type { DraftState, History, Stored } from "./view";

export const NO_DRAFT: DraftState = {
  saved: null, unsaved: null, base: null, edits: 0, saving: false, conflict: null, third: false, asideSent: null, error: null,
}

// Whether the aside kept in this pair is this window's own, so mine may
// replace it: the one it wrote last, or the one of the pair it shows.
export function ownAside(d: DraftState, pair: Local): boolean {
  if (pair.aside === d.asideSent) return true
  return !d.third && pair.aside === d.conflict?.aside
}

// Whether the window holds text the native side has not acknowledged as it
// stands: a save out, plain unsaved text, a third text, or mine beside a
// conflict that is not yet the kept aside.
export function pending(d: DraftState): boolean {
  if (d.saving) return true
  if (d.unsaved === null) return false
  return d.conflict === null || d.unsaved !== d.conflict.aside
}

export type DraftWrite = { base: string | null, text: string, aside?: string }

// The one write an automatic save may make: plain text without a conflict;
// with one, mine as aside beside the other text, unless it is already kept
// there. Never a choice, and nothing at all for a third text.
export function automaticWrite(d: DraftState): DraftWrite | null {
  if (d.unsaved === null || d.third) return null
  if (d.conflict === null) return { base: d.base, text: d.unsaved }
  if (d.unsaved === d.conflict.aside) return null
  return { base: d.conflict.rev, text: d.conflict.text, aside: d.unsaved }
}

// A third text: mine stays on screen, the stored pair is held unseen.
export function thirdText(d: DraftState, saved: Local, unsaved: string): DraftState {
  return { ...d, saved, unsaved, conflict: null, third: true, saving: false, error: null }
}

// Drops a third text and shows what is stored: a pair as the ordinary
// conflict with its aside as mine, or the plain version.
export function showStored(d: DraftState): DraftState {
  const s = d.saved
  if (s === null) return { ...d, unsaved: null, third: false, base: null }
  if (s.aside !== undefined) return { ...d, third: false, conflict: s, unsaved: s.aside, base: s.rev }
  return { ...d, third: false, conflict: null, unsaved: null, base: s.rev }
}

const rowKey = (kind: string, id: string): string => `${kind}\u0000${id}`

// Stores an entry by key; returns true when an unreadable entry has no key.
export function put(rows: Map<string, Stored>, entry: Entry): boolean {
  if (entry.kind !== "unreadable" && isRow(entry)) {
    rows.set(rowKey(entry.kind, entry.id), entry)
    return false
  }
  const key = entry.kind === "unreadable" ? (entry as { key: Key | null }).key : recoverKey(entry)
  if (key === null) return true
  rows.set(rowKey(key.kind, key.id), { kind: "unreadable", key })
  return false
}

// A version saved elsewhere arrives. The same text as mine ends any
// conflict; a shown conflict always shows the newest version, which is also
// what taking theirs takes. Unsaved text otherwise keeps the revision it was
// typed on, so saving it reports the conflict.
//
// A version that carries an aside is an open conflict, at start or from
// another window: it opens with both texts, mine being the aside. Text typed
// here that is neither of them makes a third text.
export function savedDraft(d: DraftState | undefined, saved: Local): DraftState {
  const old = d ?? NO_DRAFT
  const settled = { ...old, saved, conflict: null, base: saved.rev, third: false, asideSent: null }
  if (old.third && old.unsaved !== null) {
    // Mine became one of the stored texts, or the pair was settled to one:
    // either way it is no longer a third text.
    if (saved.text === old.unsaved) return { ...settled, unsaved: null }
    if (saved.aside === old.unsaved) return { ...old, saved, conflict: saved, base: saved.rev, third: false }
    if (saved.aside === undefined) return { ...old, saved, third: false }
    return { ...old, saved }
  }
  if (saved.aside !== undefined) {
    const typed = pending(old) && old.unsaved !== null && old.unsaved !== saved.aside && old.unsaved !== saved.text
    if (typed && !ownAside(old, saved)) return thirdText(old, saved, old.unsaved!)
    return { ...old, saved, conflict: saved, unsaved: typed ? old.unsaved : saved.aside, base: saved.rev, third: false }
  }
  if (old.unsaved === saved.text) return { ...settled, unsaved: null }
  if (old.conflict !== null) {
    if (old.conflict.aside === undefined) return { ...old, saved, conflict: saved, base: saved.rev }
    // The kept pair was settled elsewhere. Text typed here since stays, on
    // the pair's revision, so saving it reports the new conflict.
    const typed = old.unsaved !== null && old.unsaved !== old.conflict.aside
    return typed ? { ...settled, unsaved: old.unsaved, base: old.conflict.rev } : { ...settled, unsaved: null }
  }
  if (old.unsaved === null) return { ...old, saved, base: saved.rev }
  return { ...old, saved }
}

export function removeFromHistory(history: ReadonlyMap<string, History>, remove: Key[]): ReadonlyMap<string, History> {
  const ids = remove.filter((k) => k.kind === "message").map((k) => k.id)
  if (ids.length === 0) return history
  const out = new Map<string, History>()
  for (const [c, h] of history) {
    // An empty selection whose anchor left starts over at the next read.
    if (h.entries.size === 0 && !h.loading && h.anchor !== null && ids.includes(h.anchor)) continue
    if (!ids.some((id) => h.entries.has(id))) { out.set(c, h); continue }
    const entries = new Map(h.entries)
    for (const id of ids) entries.delete(id)
    out.set(c, { ...h, entries })
  }
  return out
}
