import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { App } from "./App";
import "./styles/tokens.css";
import "./styles/window.css";
import "./styles/page.css";
import "./styles/line.css";
import "./styles/facing.css";
import "./styles/dock.css";

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <App />
  </StrictMode>,
);
