import { createContext, useContext, useEffect, useState, type ReactNode } from "react";
import type { Field, Fields } from "../data/form";
import type { Snapshot } from "../data/view";
import type { Question } from "./props";

type Drafts = Map<string, { key: string; values: Fields }>;
const Memory = createContext<Drafts | null>(null);
const keyOf = (q: Pick<Question, "conversationId" | "generation" | "runId" | "id" | "rev">) =>
  JSON.stringify([q.conversationId, q.generation, q.runId, q.id, q.rev]);

// Scoped to the window's host and epoch. Never use ordinary composer
// drafts here: those are written to disk. Keep edits across a lost stream,
// a switch to another job, and a refusal of this exact revision.
export function ReplyMemory({ snapshot, children }: { snapshot: Snapshot; children: ReactNode }) {
  const [memory] = useState<Drafts>(() => new Map());
  useEffect(() => {
    if (snapshot.sync !== "live") return;
    for (const [id, draft] of memory) {
      const row = snapshot.rows.get(`request\u0000${id}`);
      if (row?.kind === "unreadable") continue;
      if (row?.kind !== "request" || keyOf(row) !== draft.key ||
          row.state === "answered" || row.state === "expired" || row.state === "cancelled") memory.delete(id);
    }
  }, [memory, snapshot.sync, snapshot.rows]);
  return <Memory.Provider value={memory}>{children}</Memory.Provider>;
}

export function useReplyDraft(q: Question) {
  const scoped = useContext(Memory);
  const [local] = useState<Drafts>(() => new Map());
  const memory = scoped ?? local;
  const [, refresh] = useState(0);
  const key = keyOf(q);
  const saved = memory.get(q.id);
  const values = saved?.key === key ? saved.values : new Map<string, Field>();
  const set = (id: string, value: Field) => {
    memory.set(q.id, { key, values: new Map(values).set(id, value) });
    refresh((n) => n + 1);
  };
  return { values, set };
}
