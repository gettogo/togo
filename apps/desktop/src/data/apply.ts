// Pure steps the store uses to apply what arrives.

import { isRow, recoverKey } from "../seam/records";
import type { Entry, Key, Local } from "../seam/types";
import type { DraftState, History, Stored } from "./view";

export const NO_DRAFT: DraftState = {
  saved: null, unsaved: null, base: null, edits: 0, saving: false, conflict: null, error: null,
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
export function savedDraft(d: DraftState | undefined, saved: Local): DraftState {
  const old = d ?? NO_DRAFT
  if (old.unsaved === saved.text) return { ...old, saved, unsaved: null, base: saved.rev, conflict: null }
  if (old.conflict !== null) return { ...old, saved, conflict: saved, base: saved.rev }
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
