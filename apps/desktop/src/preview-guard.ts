// Drives the sample by hand for the guard's browser tests, in the sample
// build only: window.__sample asks a question in the open job at a moment
// the test chooses, changes it, closes it and breaks the stream. With
// ?then=next or ?then=dismiss a stand-in answer replaces the question at
// once, or closes it, before the browser's follow-up click arrives.

import type { SamplePort } from "./data/sample";
import type { Message, Request } from "./seam/records";

export interface SampleDriver {
  /** Asks a question in the job opened by the test; returns its id. */
  ask(changes?: Partial<Request>): string;
  /** Puts the question again with the next revision and these changes. */
  revise(id: string, changes?: Partial<Request>): void;
  /** Records the question as answered at the terminal. */
  close(id: string): void;
  reconnect(): void;
}

declare global {
  interface Window {
    __sample?: SampleDriver;
  }
}

export function installDriver(port: SamplePort): void {
  const conversationId = new URLSearchParams(location.search).get("open") ?? "c05";
  const asked = new Map<string, Request>();
  let n = 0;
  const at = () => new Date().toISOString().replace(/\.\d+Z$/, "Z");
  const put = (r: Request) => { asked.set(r.id, r); port.put([r]); };

  const driver: SampleDriver = {
    ask(changes = {}) {
      const id = `guard-q${++n}`;
      const r: Request = {
        kind: "request", id, rev: "1", conversationId, generation: "g1", runId: `${conversationId}-u1`,
        question: "Run the queue tests?", action: { kind: "command", target: "atlas", command: "pnpm vitest run src/queue --reporter=dot" },
        choices: [{ id: "allow_once", label: "Allow once" }, { id: "deny", label: "Deny" }], state: "open", responseMode: "live",
        ...changes,
      };
      if (r.form) delete r.choices;
      const said: Message = {
        kind: "message", id: `${id}-m`, rev: "1", conversationId, at: at(), position: String(100_000 + n),
        author: "agent", state: "complete", body: "Asks to run the queue tests.", requestId: id,
      };
      asked.set(id, r);
      port.put([r, said]);
      return id;
    },
    revise(id, changes = {}) {
      const r = asked.get(id);
      if (r) put({ ...r, ...changes, rev: String(Number(r.rev) + 1) });
    },
    close(id) {
      const r = asked.get(id);
      if (r) put({ ...r, rev: String(Number(r.rev) + 1), state: "answered", outcome: { decision: "allowed", choiceId: "allow_once" } });
    },
    reconnect: () => port.reconnect(),
  };
  window.__sample = driver;

  const then = new URLSearchParams(location.search).get("then");
  window.addEventListener("togo:stand-in", (e) => {
    const { request } = (e as CustomEvent<{ request: string }>).detail;
    if (then === "next") { driver.close(request); driver.ask({ question: "Run the queue tests again?" }); }
    else if (then === "dismiss") driver.close(request);
  });
}
