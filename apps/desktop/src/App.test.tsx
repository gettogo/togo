// @vitest-environment jsdom
import { act, cleanup, render } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { App } from "./App";
import { conv, req } from "./data/rows";
import { rowKey } from "./data/store";
import type { Store } from "./data/store";
import type { Snapshot, Stored } from "./data/view";
import type { Row } from "./seam/records";

beforeEach(() => {
  window.matchMedia = ((query: string) => ({ matches: false, media: query, addEventListener() {}, removeEventListener() {} })) as unknown as typeof window.matchMedia;
  vi.useFakeTimers();
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  localStorage.clear();
});

function snap(epoch: string, rows: Stored[], rest: Partial<Snapshot> = {}): Snapshot {
  const map = new Map<string, Stored>();
  for (const r of rows) map.set(rowKey(r.kind, (r as Row).id), r);
  return {
    sync: "live", connection: null, stream: "w1", hostId: "h", epoch, cursor: "k",
    rows: map, incomplete: false, bodies: new Map(), history: new Map(), drafts: new Map(),
    gone: new Map(), helperChange: null, closing: false, answers: new Map(), answering: true, ...rest,
  };
}

// A store that publishes whatever snapshot the test hands it.
function fakeStore(first: Snapshot) {
  let s = first;
  const subs = new Set<() => void>();
  const store = {
    subscribe: (f: () => void) => { subs.add(f); return () => subs.delete(f); },
    getSnapshot: () => s,
    loadBody() {}, loadOlder() {}, editDraft() {}, saveDraft: async () => {}, discardDraft() {},
  } as unknown as Store;
  return { store, publish: (n: Snapshot) => act(() => { s = n; for (const f of subs) f(); }) };
}

const asking = (id: string, title: string) => [conv(id, { title }), req(`${id}-q`, { conversationId: id })];
const title = () => document.querySelector("#page-title")?.textContent ?? null;

describe("host and epoch", () => {
  it("opens the job of a new epoch instead of the one pinned before", () => {
    const { store, publish } = fakeStore(snap("e1", asking("c1", "First job")));
    render(<App store={store} />);
    expect(title()).toBe("First job");
    publish(snap("e2", asking("c2", "Second job")));
    expect(title()).toBe("Second job");
  });

  it("keeps the open job through an ordinary reconnect", () => {
    const { store, publish } = fakeStore(snap("e1", asking("c1", "First job")));
    render(<App store={store} />);
    publish(snap("e1", [...asking("c1", "First job"), ...asking("c0", "Other job")], { sync: "resyncing" }));
    publish(snap("e1", [...asking("c0", "Other job"), conv("c1", { title: "First job" })]));
    expect(title()).toBe("First job");
  });

  it("says nothing about the old epoch once a new one is shown", () => {
    const { store, publish } = fakeStore(snap("e1", asking("c1", "First job")));
    render(<App store={store} />);
    publish(snap("e1", [...asking("c1", "First job"), ...asking("c3", "Late job")]));
    publish(snap("e2", [conv("c2", { title: "Second job" })]));
    act(() => { vi.advanceTimersByTime(200); });
    expect(document.querySelector("#announcer")!.textContent).not.toMatch(/Late job/);
  });
});
