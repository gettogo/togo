// Events from the native shell. Menu items arrive as togo:find, togo:split
// and togo:focus (see the window keys). Before a window closes or the app
// quits the shell sends togo:closing with a numbered attempt, then reads
// togoClosing for that number. Editing stops at once. Only saving: false
// with an empty unsaved list for the same attempt proves every draft is
// acknowledged as it stands; anything else counts as not saved.
// togo:closing-cancelled with the same number lets editing return; a
// cancel or a result of any other attempt is ignored.

import type { Store } from "./data/store";

export type Closing = { attempt: number, saving: boolean, unsaved?: string[] }

declare global {
  var togoClosing: Closing | undefined
}

const attemptOf = (e: Event): number | null => {
  const n = (e as CustomEvent<{ attempt?: unknown }>).detail?.attempt
  return typeof n === "number" && Number.isSafeInteger(n) ? n : null
}

export function listenToShell(store: Pick<Store, "flushDrafts" | "cancelClosing">, target: EventTarget = window): () => void {
  let current: number | null = null
  // One flush at a time: an attempt that comes while one runs starts after
  // it. Otherwise the flush starts now, so editing stops at once.
  let running: Promise<unknown> | null = null
  const closing = (e: Event) => {
    const attempt = attemptOf(e)
    if (attempt === null) return
    current = attempt
    globalThis.togoClosing = { attempt, saving: true }
    // An attempt called off while it waited must not stop editing again.
    const run = running
      ? running.then(() => current === attempt ? store.flushDrafts() : undefined)
      : store.flushDrafts()
    const done = run.catch(() => undefined)
    running = done
    void done.then(() => { if (running === done) running = null })
    run.then(
      (unsaved) => { if (unsaved && current === attempt) globalThis.togoClosing = { attempt, saving: false, unsaved } },
      // A failed flush proves nothing: no list.
      () => { if (current === attempt) globalThis.togoClosing = { attempt, saving: false } },
    )
  }
  const stay = (e: Event) => {
    const attempt = attemptOf(e)
    if (attempt === null || attempt !== current) return
    current = null
    globalThis.togoClosing = undefined
    store.cancelClosing()
  }
  target.addEventListener("togo:closing", closing)
  target.addEventListener("togo:closing-cancelled", stay)
  return () => {
    target.removeEventListener("togo:closing", closing)
    target.removeEventListener("togo:closing-cancelled", stay)
  }
}
