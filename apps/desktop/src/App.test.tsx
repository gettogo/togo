// @vitest-environment jsdom
import { act, cleanup, render } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { App } from "./App";
import { fireEvent, screen } from "@testing-library/react";
import { FakeNative, flush } from "./data/fake-native";
import { change, conv, itemMsg, req, run, state, T } from "./data/rows";
import { createStore, rowKey } from "./data/store";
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
    gone: new Map(), helperChange: null, closing: false, answers: new Map(), answering: true, patches: new Map(), ...rest,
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

describe("job announcements", () => {
  const status = () => document.querySelector("#announcer")!.textContent;
  const settle = () => act(() => { vi.advanceTimersByTime(200); });

  it("clears an answered job even when another job still needs attention", () => {
    const other = asking("c2", "Other job");
    const job = conv("c1", { title: "Prepare the label", agent: "opencode" });
    const { store, publish } = fakeStore(snap("e1", [job, ...other]));
    render(<App store={store} />);
    settle();
    expect(status()).toBe("");

    publish(snap("e1", [job, req("q1"), ...other]));
    settle();
    expect(status()).toBe("Prepare the label needs you.");

    const answered = req("q1", { rev: "2", state: "answered", outcome: { decision: "allowed", choiceId: "allow" } });
    publish(snap("e1", [job, answered, run("u1", { phase: "completed", endedAt: T }), ...other]));
    expect(status()).toBe("");

    publish(snap("e1", [job, answered, req("q2"), ...other]));
    settle();
    expect(status()).toBe("Prepare the label needs you.");
  });

  it("cancels a pending announcement when the last job disappears", () => {
    const { store, publish } = fakeStore(snap("e1", [conv("c1")]));
    render(<App store={store} />);
    publish(snap("e1", asking("c1", "Late job")));
    publish(snap("e1", []));
    settle();
    expect(status()).toBe("");

    publish(snap("e1", asking("c1", "Next job")));
    settle();
    expect(status()).toBe("Next job needs you.");
  });
});

describe("a changed file", () => {
  const PATCH = "diff --git a/src/a.ts b/src/a.ts\nindex 1..2 100644\n--- a/src/a.ts\n+++ b/src/a.ts\n@@ -1,2 +1,2 @@\n one\n-two\n+three\n";
  const files = [{ path: "src/a.ts", added: 1, removed: 1 }, { path: "src/b.ts", added: 4, removed: 0 }];
  const edit = itemMsg("m1", "1", { id: "i1", seq: 1, at: T, kind: "tool", tool: {
    callId: "t1", name: "edit", title: "Edit two files", category: "edit", state: "ok", startedAt: T, endedAt: T, files } }, { runId: "u1" });
  const rows = [conv("c1", { title: "Job" }), run("u1", { phase: "completed", endedAt: T }), edit, change("d1", "src/a.ts")];
  const copy = (entries: unknown[], epoch = "e1") => ({ type: "copy", hostId: "h1", epoch, cursor: "k1", state: state(), part: 0, last: true, entries, drafts: [] }) as never;
  const settle = () => act(async () => { await flush(); });

  let store: Store;
  async function open() {
    const native = new FakeNative();
    store = createStore(native);
    render(<App store={store} />);
    store.start();
    native.reply("subscribe", { ok: true });
    await settle();
    native.emit(copy(rows));
    await settle();
    return native;
  }
  // The next stream brings these records.
  async function again(native: FakeNative, entries: unknown[], epoch = "e1") {
    native.reply("subscribe", { ok: true });
    await settle();
    native.emit(copy(entries, epoch));
    await settle();
  }
  const added = () => document.querySelector("#work .dl.add .t")?.textContent ?? null;
  const reading = () => screen.queryByText("Reading the changed lines.");
  const asked = (native: FakeNative) => native.asks.filter((a) => a.ask.op === "patch").map((a) => a.ask);
  const row = () => screen.getByRole("button", { name: /src\/a\.ts, 1 added, 1 removed/ });

  it("opens to the lines the native side read for its change, asked for when the row opens", async () => {
    const native = await open();
    expect(asked(native)).toEqual([]);
    // Only the file with a change record can be opened.
    expect(document.querySelectorAll("#work button.fr")).toHaveLength(1);
    fireEvent.click(row());
    await settle();
    expect(asked(native)).toEqual([{ op: "patch", stream: "w1", changeId: "d1", rev: "1" }]);
    expect(screen.getByText("Reading the changed lines.")).toBeTruthy();
    native.reply("patch", { body: PATCH, rev: "1" });
    await settle();
    expect(document.querySelector("#work .dl.del .t")!.textContent).toBe("two");
    expect(document.querySelector("#work .dl.add .t")!.textContent).toBe("three");
    expect(asked(native)).toHaveLength(1);
  });

  it("shows the new lines by itself when the change is recorded again", async () => {
    const native = await open();
    fireEvent.click(row());
    await settle();
    native.reply("patch", { body: PATCH, rev: "1" });
    await settle();
    await act(async () => {
      native.emit({ type: "batch", cursor: "k2", part: 0, last: true, entries: [change("d1", "src/a.ts", { rev: "2" })], drafts: [], remove: [], grow: [] } as never);
      await flush();
    });
    expect(screen.getByText("Reading the changed lines.")).toBeTruthy();
    expect(asked(native).at(-1)).toEqual({ op: "patch", stream: "w1", changeId: "d1", rev: "2" });
    native.reply("patch", { body: PATCH.replace("+three", "+four"), rev: "2" });
    await settle();
    expect(document.querySelector("#work .dl.add .t")!.textContent).toBe("four");
  });

  it("is a plain row again while its lines cannot be read", async () => {
    const native = await open();
    fireEvent.click(row());
    await settle();
    native.reply("patch", { error: "busy" });
    await settle();
    expect(document.querySelector("#work button.fr")).toBeNull();
    expect(document.querySelector("#work .hunks")).toBeNull();
    expect(asked(native)).toHaveLength(1);
  });

  it("reads a change of another epoch anew, also under the same id and revision", async () => {
    const native = await open();
    fireEvent.click(row());
    await settle();
    native.reply("patch", { body: PATCH, rev: "1" });
    await settle();
    expect(added()).toBe("three");
    await act(async () => { store.retry(); await flush(); });
    await again(native, rows, "e2");
    expect(asked(native)).toHaveLength(1);
    fireEvent.click(row());
    await settle();
    expect(added()).toBeNull();
    expect(reading()).toBeTruthy();
    expect(asked(native)).toEqual([
      { op: "patch", stream: "w1", changeId: "d1", rev: "1" }, { op: "patch", stream: "w2", changeId: "d1", rev: "1" }]);
    native.reply("patch", { body: PATCH.replace("+three", "+four"), rev: "1" });
    await settle();
    expect(added()).toBe("four");
  });

  it("asks for the change that took the place of the one being read behind an open row", async () => {
    const native = await open();
    fireEvent.click(row());
    await settle();
    const old = asked(native)[0]!;
    await act(async () => { native.emit({ type: "reset", reason: "lag" }); await flush(); });
    await again(native, [...rows.slice(0, 3), change("d2", "src/a.ts")]);
    expect(asked(native)).toEqual([old, { op: "patch", stream: "w2", changeId: "d2", rev: "1" }]);
    native.answerAsk(old, { stream: "w1", body: PATCH, rev: "1" });
    await settle();
    expect(asked(native)).toHaveLength(2);
    expect(added()).toBeNull();
    expect(reading()).toBeTruthy();
    native.reply("patch", { body: PATCH.replace("+three", "+four"), rev: "1" });
    await settle();
    expect(reading()).toBeNull();
    expect(added()).toBe("four");
  });

  it("asks a busy native side again three times for an open row, and then no more", async () => {
    const native = await open();
    fireEvent.click(row());
    await settle();
    for (const [n, pause] of [[1, 1_000], [2, 2_000], [3, 3_000]] as const) {
      native.reply("patch", { error: "busy" });
      await settle();
      expect(asked(native)).toHaveLength(n);
      await act(async () => { vi.advanceTimersByTime(pause); await flush(); });
      expect(asked(native)).toHaveLength(n + 1);
    }
    native.reply("patch", { error: "busy" });
    await settle();
    await act(async () => { vi.advanceTimersByTime(30_000); await flush(); });
    expect(asked(native)).toHaveLength(4);
    expect(native.open("patch")).toEqual([]);
  });
});
