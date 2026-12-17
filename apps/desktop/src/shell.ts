// Events from the native shell. Menu items arrive as togo:find, togo:split
// and togo:focus (see the window keys). Before a window closes or the app
// quits the shell sends togo:closing, then waits at most two seconds while
// togoSaving is true. This is the only way drafts are saved on the way out.

import type { Store } from "./data/store";

declare global {
  var togoSaving: boolean | undefined
}

export function listenToShell(store: Pick<Store, "flushDrafts">, target: EventTarget = window): () => void {
  const closing = () => {
    globalThis.togoSaving = true
    void store.flushDrafts().finally(() => { globalThis.togoSaving = false })
  }
  target.addEventListener("togo:closing", closing)
  return () => target.removeEventListener("togo:closing", closing)
}
