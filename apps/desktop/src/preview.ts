// Holds the sample at a chosen moment, for pictures and checks in a browser.
// ?at=13000 moves the clock, ?type=text types into the opened job's draft
// first, ?helper shows a second helper and ?play keeps the clock running.
// ?shape reshapes the copy (see preview-states.ts). The sample build also
// gets a driver for the guard's tests (see preview-guard.ts). ?open and ?layout are
// read by the window itself.

import { ARRIVING, samplePort } from "./data/sample";
import { createStore, type Store } from "./data/store";
import { shapeAsked, shaped } from "./preview-states";

const params = () => new URLSearchParams(location.search);
const KEYS = ["at", "type", "helper", "play", "still", "shape"];

export const previewAsked = (): boolean => KEYS.some((k) => params().has(k));

export async function openPreview(): Promise<{ store: Store; sample: true }> {
  const p = params();
  const shape = shapeAsked(p.get("shape"));
  const port = samplePort(shape?.kind === "ask" ? { extra: ARRIVING } : {});
  const store = createStore(shape ? shaped(port, shape) : port);
  store.start();
  // Wait for the first copy, so the clock moves the same world every time.
  await new Promise<void>((done) => {
    const off = store.subscribe(() => {
      if (store.getSnapshot().sync === "live") { off(); done(); }
    });
  });
  // With no job named, the sample opens on the one that shows the most.
  if (!p.has("open")) { p.set("open", "c01"); history.replaceState(null, "", `?${p}`); }
  const open = p.get("open");
  const typed = p.get("type");
  if (open && typed) store.editDraft(open, typed);
  const at = Number(p.get("at") ?? 0);
  if (at) port.step(at);
  if (p.has("helper")) port.helperChange();
  if (p.has("play")) port.autoplay();
  if (import.meta.env.MODE === "sample") (await import("./preview-guard")).installDriver(port);
  return { store, sample: true };
}
