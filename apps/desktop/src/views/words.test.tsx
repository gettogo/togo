// @vitest-environment jsdom
import { cleanup, fireEvent, render } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import { conv, itemMsg, msg, refMsg, req, run } from "../data/rows";
import { jobs, line, question } from "../data/select";
import type { Snapshot, Stored } from "../data/view";
import { rowKey } from "../data/store";
import type { RequestState, Row } from "../seam/records";
import { recordedAnswers, toGroups, toItems, toMachine, toQuestion } from "./adapt";
import { Line } from "./Line";
import { ReplyMemory } from "./ReplyMemory";
import { Plate } from "./Plate";
import type { JobRow, Question } from "./props";
import { questionStatus, runText, stateText } from "./words";

afterEach(cleanup);

function snap(rows: Stored[], rest: Partial<Snapshot> = {}): Snapshot {
  const map = new Map<string, Stored>();
  for (const r of rows) map.set(rowKey(r.kind, (r as Row).id), r);
  return {
    sync: "live", connection: null, stream: "w1", hostId: "h", epoch: "e", cursor: "k",
    rows: map, incomplete: false, bodies: new Map(), history: new Map(), drafts: new Map(),
    gone: new Map(), helperChange: null, closing: false, answers: new Map(), answering: true, patches: new Map(), ...rest,
  };
}
const asQ = (s: Snapshot, id = "q1"): Question => toQuestion(question(s, id)!, "Sample machine");
const lineText = (q: Question) => {
  render(<Line items={[{ kind: "question", id: "m1", rev: "1", requestId: q.id }]} questions={new Map([[q.id, q]])} agent="Pi" shown={null} covered={new Set()} paned onPlate={new Set()} now={0} onPick={() => {}} />);
  return document.querySelector("[data-request] em")!.textContent;
};
const row = (s: Snapshot): JobRow => toGroups(jobs(s))[0]!.rows[0] as JobRow;

describe("prompt delivery", () => {
  const prompt = { author: "user", commandId: "send", state: "withdrawn" } as const;
  const receipt = { kind: "receipt", id: "send", rev: "3", conversationId: "c1", messageId: "m", state: "withdrawn" } as const;
  const items = (s: Snapshot) => toItems(line(s, "c1").entries);
  const show = (s: Snapshot) => render(<Line items={items(s)} questions={new Map()} agent="Pi" shown={null} covered={new Set()} paned onPlate={new Set()} now={0} onPick={() => {}} />);

  it("keeps the original prompt and the helper's complete explanation on a fresh copy without receipts", () => {
    const body = "draft\n".repeat(800) + "end of draft";
    const reason = "Check the input.\n" + "x".repeat(1500) + "<strong>still there</strong>";
    const { container } = show(snap([msg("m", "1", { ...prompt, body, reason })]));
    expect(container.querySelector(".me")?.textContent).toBe(body);
    expect(container.querySelector(".tag")?.textContent).toContain(reason);
    expect(container.querySelector("strong")).toBeNull();
  });

  it("uses only the receipt that owns the message, even when a retry shares its ID", () => {
    const m = msg("m", "1", prompt);
    const r = { ...receipt, reason: "Check the input." };
    expect(items(snap([m, r]))[0]).toMatchObject({ reason: r.reason });
    for (const stale of [{ id: "retry" }, { messageId: "other" }, { state: "applied" as const }]) {
      expect(items(snap([m, { ...r, ...stale }]))[0]).not.toHaveProperty("reason");
    }
  });

  it("updates a hold from a receipt alone without suggesting that this prompt was sent", () => {
    const m = msg("m", "1", { ...prompt, state: "queued" });
    const r = { ...receipt, state: "accepted" as const };
    const held = items(snap([m, { ...r, holdReason: "delivery_unknown" }]));
    expect(held[0]).toMatchObject({ state: "queued", reason: expect.stringContaining("earlier") });
    expect(items(snap([m, { ...r, rev: "4" }]))[0]).not.toHaveProperty("reason");
  });

  it("keeps a possible duplicate distinct from a withdrawal and clears it once confirmed", () => {
    const m = msg("m", "1", { ...prompt, state: "uncertain" });
    const r = { ...receipt, state: "uncertain", reason: "possible_duplicate" } as const;
    expect(items(snap([m, r]))[0]).toMatchObject({ state: "uncertain", reason: expect.stringContaining("twice") });
    expect(items(snap([{ ...m, state: "complete" }, r]))[0]).not.toHaveProperty("reason");
  });

  it("keeps the reason with a history message after its receipt leaves the live copy", () => {
    const m = msg("m", "1", { ...prompt, reason: "The record changed." });
    const history = { entries: new Map([[m.id, m]]), anchor: "m2", next: null, loading: false, refreshing: false, done: true, error: null };
    const s = snap([msg("m2", "2")], { history: new Map([["c1", history]]) });
    expect(items(s)[0]).toMatchObject({ id: "m", text: "text m", reason: m.reason });
  });

  it("shows the reason while a referenced prompt loads and when its text arrives", () => {
    const m = refMsg("m", "1", "ref", { ...prompt, reason: "Check the input." });
    expect(show(snap([m])).container.textContent).toContain(m.reason);
    cleanup();
    const { container } = show(snap([m], { bodies: new Map([["m", { state: "ready", rev: "1", text: "full prompt" }]]) }));
    expect(container.textContent).toContain("full prompt");
    expect(container.textContent).toContain(m.reason);
  });
});

describe("question words", () => {
  it("keeps a live request in doubt pending, in the same words on the index and the line", () => {
    const s = snap([conv("c1"), req("q1", { state: "uncertain" })]);
    const q = asQ(s);
    expect(questionStatus(q)).toBe("Answer not confirmed");
    expect(lineText(q)).toBe("Answer not confirmed");
    expect(stateText(row(s))).toBe("Answer not confirmed");
    const gone = asQ(snap([conv("c1")], { gone: new Map([["q1", req("q1", { state: "uncertain" })]]) }));
    expect(questionStatus(gone)).toBe("Closed");
  });

  it("says an answer is on its way for a claimed request, names no device and offers no answer", () => {
    const q = asQ(snap([conv("c1"), req("q1", { state: "claimed" })]));
    expect(lineText(q)).toBe("Answer on its way");
    cleanup();
    const { container } = render(<Plate q={q} run={null} arrive={false} inPane now={0} onShowStep={() => {}} />);
    const text = container.textContent!;
    expect(text).toContain("Answer on its way");
    expect(text).not.toMatch(/device|Answer in the terminal/);
    // Only copying the command is offered; nothing answers.
    expect([...container.querySelectorAll("button")].map((b) => b.getAttribute("aria-label"))).toEqual(["Copy the exact command"]);
  });

  it("says only what the record holds for cancelled, expired and answered requests", () => {
    const at = (state: RequestState) => questionStatus(asQ(snap([conv("c1"), req("q1", { state })])));
    expect(at("cancelled")).toBe("Cancelled");
    expect(at("expired")).toBe("Expired");
    expect(at("answered")).toBe("Answered");
  });
});

describe("job states", () => {
  it("says a job whose run waits is waiting, not working", () => {
    const s = snap([conv("c1", { activeRunId: "u1" }), run("u1", { id: "u1", phase: "waiting" })]);
    expect(stateText(row(s))).toBe("Waiting");
  });
});

describe("turn results", () => {
  const turn = (state: string, ended: string | null = "2026-12-16T10:00:00Z") =>
    toItems([{ kind: "message", live: true, text: null, message: itemMsg("t1", "1", { kind: "turn", turn: { state, startedAt: "2026-12-16T10:00:00Z", endedAt: ended, steps: null, filesChanged: null } }) }]);
  const phase = (state: string) => { const it = turn(state)[0]!; return it.kind === "result" ? it.run.phase : null; };

  it("reads turn states as the helper does", () => {
    expect(phase("interrupted")).toBe("stopped");
    expect(phase("cancelled")).toBe("stopped");
    expect(phase("denied")).toBe("failed");
    expect(phase("idle")).toBe("completed");
    expect(phase("waiting")).toBe("waiting");
    expect(phase("mystery")).toBe("unknown");
    const it = turn("interrupted")[0]!;
    expect(it.kind === "result" && runText(it.run)).toBe("Stopped after 0 s");
  });
});

describe("machine name", () => {
  it("says this machine until a helper has named it", () => {
    const first = { phase: "offline", machine: "", verifiedAt: null } as const;
    expect(toMachine({ connection: first, helperChange: null, sync: "live" } as never).name).toBe("This machine");
    expect(toMachine({ connection: { ...first, machine: "Studio" }, helperChange: null, sync: "live" } as never).name).toBe("Studio");
  });
});

it("keeps words in this window on return to the same request, never on a replacement", () => {
  const r = req("q1", { action: {kind:"question",target:"atlas"}, choices: [{id:"type",label:"Other",acceptsText:true}] });
  const copy = snap([conv("c1"), r]);
  const q = { ...asQ(copy), answerable: ["type"] };
  const view = (rev: string | null, s = copy) => (
    <ReplyMemory snapshot={s}>
      {rev && <Plate q={{...q,rev}} run={null} arrive={false} inPane now={0} onShowStep={() => {}} onAnswer={() => {}} />}
    </ReplyMemory>
  );
  const ui = render(view("1"));
  fireEvent.change(ui.getByRole("textbox"), {target:{value:"keep my words"}});
  ui.rerender(view(null, snap([], {sync:"resyncing"})));
  ui.rerender(view("1"));
  expect((ui.getByRole("textbox") as HTMLTextAreaElement).value).toBe("keep my words");
  ui.rerender(view("2", snap([conv("c1"),{...r,rev:"2"}])));
  expect((ui.getByRole("textbox") as HTMLTextAreaElement).value).toBe("");
});

it("reports the recorded picks and words without deriving an answer from closure", () => {
  const q = {id:"a",prompt:"Pick",multi:true,allowText:true,options:[{id:"x",label:"Mac"}]};
  const read = (answer: object) => recordedAnswers([{kind:"message", text:null, live:false, message:itemMsg("m","1",{
    kind:"question",question:{requestId:"q1",questions:[q],...answer},
  })}]).get("q1");
  expect(read({answered:{a:["x"]},answeredInWords:["a"]})).toEqual(["Mac · Answered in words"]);
  expect(read({answered:{a:[]}})).toBeUndefined();
});
