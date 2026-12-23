// The request, never a transcript item, names the fields we may answer.
// Keep the draft local to its presentation. Only the answer crosses the bridge.
import { answerValue } from "../seam/check";
import type { HarnessQuestion } from "../seam/harness";
import type { Choice } from "../seam/records";
import type { FormAnswer } from "../seam/types";

export type Field = { picks: readonly string[], text: string }
export type Fields = ReadonlyMap<string, Field>
export type Filled = { field: HarnessQuestion, value: Field, issue: string | null }

export function initial(q: HarnessQuestion): Field {
  const values = q.default ?? []
  const choices = q.options.map((o) => o.id)
  return { picks: choices.filter((id) => values.includes(id)), text: values.find((v) => !choices.includes(v)) ?? "" }
}

export function wordsIssue(agent: string, options: readonly Pick<Choice, "id" | "label">[], text: string): string | null {
  if (!text || (agent === "claude" || agent === "codex") && !text.trim()) return "Enter an answer."
  if (!answerValue(text)) return "Use up to 4,096 bytes of plain text."
  if (options.some((o) => o.id === text || agent === "claude" && (o.id === text.trim() || o.label === text.trim())))
    return "That text matches a choice. Select that choice instead."
  return null
}

// Evaluate in display order. Only a visible answer can make a later field
// visible. Keep hidden values editable if their condition becomes true again.
export function fill(questions: HarnessQuestion[], draft: Fields, agent: string, defaults = true) {
  const shown: Filled[] = []
  const active = new Map<string, string[]>()
  const answers: FormAnswer[] = []
  let valid = true
  for (const q of questions) {
    if (q.secret) return { shown: [], answers: null }
    if (q.when) {
      const parent = active.get(q.when.question)
      if (!parent || !q.when.equals.some((v) => parent.includes(v))) continue
    }
    const value = draft.get(q.id) ?? (defaults ? initial(q) : { picks: [], text: "" })
    const { picks, text } = value
    const ids = q.options.map((o) => o.id).filter((id) => picks.includes(id))
    const values = text ? [...ids, text] : ids
    active.set(q.id, values)
    let issue = null
    if (ids.length !== picks.length || ids.some((id) => !answerValue(id)) || text && !q.allowText || !q.multi && values.length > 1) {
      issue = "Check the choices for this question."
    } else if (text) {
      issue = wordsIssue(agent, q.options, text)
      if (!issue && (agent === "opencode" || agent === "opencode2") && q.id.endsWith("#") &&
          (!Number.isFinite(Number(text)) || JSON.stringify(Number(text)) !== text))
        issue = "Enter a number without extra spaces or trailing decimals."
    }
    shown.push({ field: q, value, issue })
    if (issue || (!values.length && q.required !== false)) valid = false
    if (values.length) answers.push({ questionId: q.id, ...(ids.length ? { optionIds: ids } : {}), ...(text ? { text } : {}) })
  }
  return { shown, answers: valid ? answers : null }
}

// A supplied answer already includes confirmed defaults. Never fill in a
// missing value here or reorder a malformed command to make it pass.
export function matches(questions: HarnessQuestion[], answers: FormAnswer[], agent: string): boolean {
  const draft = new Map(answers.map((a) => [a.questionId, { picks: a.optionIds ?? [], text: a.text ?? "" }]))
  const expected = fill(questions, draft, agent, false).answers
  return !!expected && expected.length === answers.length && expected.every((e, i) => {
    const a = answers[i]!
    return e.questionId === a.questionId && e.text === a.text && e.optionIds?.length === a.optionIds?.length
      && !e.optionIds?.some((id, j) => id !== a.optionIds?.[j])
  })
}
