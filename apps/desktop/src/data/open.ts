// Picks the port for this window: the native side inside the app, the
// sample everywhere else, so the window can be developed in a browser.

import { nativePort } from "../seam/port";
import { samplePort } from "./sample";
import { createStore, type Store } from "./store";

export async function openStore(): Promise<{ store: Store, sample: boolean }> {
  const native = await nativePort()
  if (native) {
    const store = createStore(native)
    store.start()
    return { store, sample: false }
  }
  const port = samplePort()
  const store = createStore(port)
  store.start()
  port.autoplay()
  return { store, sample: true }
}
