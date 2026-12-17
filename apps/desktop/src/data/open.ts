// Picks the port for this window: the native side inside the app. The
// sample serves only the development server, so a build never carries it.

import { nativePort } from "../seam/port";
import { createStore, type Store } from "./store";

export async function openStore(): Promise<{ store: Store, sample: boolean }> {
  const native = await nativePort()
  if (native) {
    const store = createStore(native)
    store.start()
    return { store, sample: false }
  }
  if (import.meta.env.DEV) {
    const { samplePort } = await import("./sample")
    const port = samplePort()
    const store = createStore(port)
    store.start()
    port.autoplay()
    return { store, sample: true }
  }
  throw new Error("This window runs only inside the app.")
}
