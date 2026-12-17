import { describe, expect, it } from "vitest";
import { samplePort } from "../data/sample";
import { toItems, toQuestion } from "./adapt";
import { questionOutcome } from "./words";
import { StandIn } from "./standin";

const settle = async () => {
  for (let i = 0; i < 40; i++) await new Promise((r) => setTimeout(r, 0));
};

async function open() {
  const port = samplePort();
  const s = new StandIn(port);
  await s.start();
  await settle();
  return { port, s };
}

describe("draft conflict", () => {
  it("keeps both texts when another window saves first, until the reader picks", async () => {
    const { port, s } = await open();
    expect(s.drafts.get("c09")?.saved?.rev).toBe("d1");
    s.edit("c09", "Mine: check the indexes first.");
    // The other window saves before this one does.
    port.step(5_000);
    await settle();
    const d = s.drafts.get("c09")!;
    expect(d.unsaved).toBe("Mine: check the indexes first.");
    expect(d.conflict?.text).toBe("Also list the rollback steps, and who signs off on each.");

    // Typing on keeps the other text too.
    s.edit("c09", "Mine: check the indexes first, then the views.");
    expect(s.drafts.get("c09")!.conflict).not.toBeNull();

    s.resolve("c09", "mine");
    await settle();
    const kept = s.drafts.get("c09")!;
    expect(kept.conflict).toBeNull();
    expect(kept.saved?.text).toBe("Mine: check the indexes first, then the views.");
  });

  it("takes the other text when the reader chooses it", async () => {
    const { port, s } = await open();
    s.edit("c09", "Mine.");
    port.step(5_000);
    await settle();
    s.resolve("c09", "theirs");
    const d = s.drafts.get("c09")!;
    expect(d.unsaved).toBeNull();
    expect(d.saved?.rev).toBe("d2");
  });
});

describe("questions on the line", () => {
  it("shows one stop per request, and says Closed when the result is unknown", async () => {
    const { port, s } = await open();
    const items = toItems(s.line("c01").entries, "opencode");
    expect(items.filter((i) => i.kind === "question")).toHaveLength(1);

    port.step(10_000);
    await settle();
    const q = s.question("c08-q1")!;
    expect(q.gone).toBe(true);
    expect(q.outcome).toBeNull();
    expect(q.phase).toBe("closed");
    expect(questionOutcome(toQuestion(q, "Sample machine"))).toBe("Closed");
  });
});
