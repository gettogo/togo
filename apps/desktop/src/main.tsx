// Entry point: opens the store for this window and mounts the views.

import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { App } from "./App";
import { openStore } from "./data/open";
import { openPreview, previewAsked } from "./preview";
import "./styles/tokens.css";
import "./styles/window.css";
import "./styles/index.css";
import "./styles/page.css";
import "./styles/line.css";
import "./styles/facing.css";
import "./styles/dock.css";

// A query string holds the sample at a moment for pictures and checks; see preview.ts.
const { store } = previewAsked() ? await openPreview() : await openStore()

// The native shell waits on this before closing the window; it saves every
// unsaved draft and returns within two seconds.
declare global { interface Window { flushDrafts?: () => Promise<void> } }
window.flushDrafts = () => store.flushDrafts()
addEventListener("pagehide", () => void store.flushDrafts())
createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <App store={store} />
  </StrictMode>,
)
