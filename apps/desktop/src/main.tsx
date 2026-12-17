// Entry point: opens the store for this window and mounts the views.

import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { App } from "./App";
import { openStore } from "./data/open";
import { listenToShell } from "./shell";
import "./styles/tokens.css";
import "./styles/window.css";
import "./styles/index.css";
import "./styles/page.css";
import "./styles/line.css";
import "./styles/facing.css";
import "./styles/dock.css";

// In development a query string holds the sample at a moment for pictures
// and checks; see preview.ts. A build has only the native port.
async function open() {
  if (import.meta.env.DEV) {
    const preview = await import("./preview")
    if (preview.previewAsked()) return preview.openPreview()
  }
  return openStore()
}

const { store } = await open()
listenToShell(store)
createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <App store={store} />
  </StrictMode>,
)
