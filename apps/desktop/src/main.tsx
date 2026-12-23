// Entry point: opens the store for this window and mounts the views.

import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { App } from "./App";
import { openStore } from "./data/open";
import { listenToShell } from "./shell";
import { Failed } from "./views/Failed";
import { inTauri } from "./seam/port";
import "./styles/tokens.css";
import "./styles/list.css";
import "./styles/sheet.css";
import "./styles/work.css";
import "./styles/motion.css";
import "./styles/trace.css";

// In development, and in a build made with the sample mode, a query string
// holds the sample at a moment for pictures and checks; see preview.ts.
// Any other build has only the native port.
async function open() {
  if (import.meta.env.DEV || import.meta.env.MODE === "sample") {
    const preview = await import("./preview")
    if (preview.previewAsked()) return preview.openPreview()
  }
  return openStore()
}

// Only the Mac window draws its own buttons over the page; the top line leaves them room.
if (inTauri() && /Mac/.test(navigator.userAgent)) document.documentElement.dataset.lights = "1"

const { store } = await open()
listenToShell(store)
createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <Failed>
      <App store={store} />
    </Failed>
  </StrictMode>,
)
