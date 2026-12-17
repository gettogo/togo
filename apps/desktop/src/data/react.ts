// The store in React: a component reads the latest snapshot and re-renders
// when a new one is published.

import { useSyncExternalStore } from "react";
import type { Store } from "./store";
import type { Snapshot } from "./view";

export function useSnapshot(store: Store): Snapshot {
  return useSyncExternalStore(store.subscribe, store.getSnapshot, store.getSnapshot)
}
