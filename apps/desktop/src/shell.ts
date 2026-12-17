// Events from the native shell. Menu items arrive as togo:find, togo:split
// and togo:focus (see the window keys). Before a window closes or the app
// quits the shell sends togo:closing, then waits at most two seconds while
// togoSaving is true. This is the only way drafts are saved on the way out.
// Editing stops at once. togoSaving turns false only when every draft is
// acknowledged as it stands, or the time is up; togoUnsaved then lists the
// conversations whose text is not saved, empty on success.
// togo:closing-cancelled lets editing return.

import type { Store } from "./data/store";

declare global {
  var togoSaving: boolean | undefined
  var togoUnsaved: string[] | undefined
}

export function listenToShell(store: Pick<Store, "flushDrafts" | "cancelClosing">, target: EventTarget = window): () => void {
  const closing = () => {
    globalThis.togoSaving = true
    globalThis.togoUnsaved = undefined
    store.flushDrafts().then(
      (unsaved) => { globalThis.togoUnsaved = unsaved },
      () => { globalThis.togoUnsaved = ["*"] },
    ).finally(() => { globalThis.togoSaving = false })
  }
  const stay = () => store.cancelClosing()
  target.addEventListener("togo:closing", closing)
  target.addEventListener("togo:closing-cancelled", stay)
  return () => {
    target.removeEventListener("togo:closing", closing)
    target.removeEventListener("togo:closing-cancelled", stay)
  }
}
