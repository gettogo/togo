// Entry point. The views mount here; until then it shows the copy's state.

import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { openStore } from "./data/open";
import { useSnapshot } from "./data/react";
import { jobs } from "./data/select";
import type { Store } from "./data/store";

function Status({ store }: { store: Store }) {
  const s = useSnapshot(store)
  const all = jobs(s).flatMap((p) => p.jobs)
  return <p>{s.sync} · {all.length} jobs · {all.filter((j) => j.needsYou).length} need you</p>
}

const { store } = await openStore()
createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <Status store={store} />
  </StrictMode>,
)
