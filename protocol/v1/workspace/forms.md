# Whole forms

A person answers a form once. One request revision covers every question. One command claims it and one receipt tracks delivery. An agent may ask several questions with the same wording. Keep their identities separate.

## Open a stream

Offer `forms.v1` in the `features` of `workspace.open`. Use it only if the helper returns it on this stream. It adds two [command shapes](form.schema.json) and a form of the existing [request record](record.schema.json). It also adds the `role` and `detail` of a request's choices and the `unanswerable` text of a [request](README.md#inspecting-a-permission). The hello capability stays `workspace.v1`.

- With agreement, send the complete `form` in place of `choices` on a form request. Keep `question` as the short summary. Only `action.kind` equal to `question` can carry a form. Permissions and ordinary single choices keep their existing commands.
- Without agreement, keep the existing first question and choices for display. When a single explicit choice answers the entire question, keep those options live even if the field is optional or has a default. Show only the real options for that fallback. The client sends and resolves a scalar pick. Only the negotiated form can carry an omission or a custom answer to that field. All other form requests stay `terminal` and a scalar answer gets `terminal_only`. Reject unnegotiated form commands as invalid parameters before admission. Never apply just the first field.
- Use the same projection for snapshots and every follow event, including replay. Offer the conversation action `answer` only if an open request can be answered on that stream. A separate live request can still make it available. Keep IDs, revisions and receipts common to both streams. Bind cached records, pages and cursors to the negotiated projection. On a change in either direction replace the copy from a fresh snapshot before acting. Keep pending command IDs and reconcile by receipt.
- Only enable an answer on a complete, current, open, live form with that action. Require a matching conversation, generation, run and request. Check the pending request even if history is loading. A transcript item alone never enables an answer. If the helper cannot describe or deliver the whole form faithfully, keep it terminal-only. Never shorten the form to fit a frame. Where the route takes less than the agent's question allows, such as one listed choice and no words, the published form allows just that, and any other answer is refused.

Compare the [agreed stream](fixtures/forms/whole.json) and the [older client](fixtures/forms/legacy.json) at the same cursor.

## Private input

If the source marks even one field secret, the entire [request stays in the terminal](fixtures/forms/secret.json), including when the marked field is optional or inactive. Preserve its prompt and `secret: true`. Omit that field's options, every default and all answer values. In Protocol 1 the item also has `answerable: false`. Never offer, accept, store or log a value for this request. Reject direct replies even when they omit the marked field. A closure can show that the request ended without reporting values.

## Display and submit

`form.questions` holds 1 to 64 ordered [harness questions](../schema.json#/$defs/HarnessQuestion). Preserve headers, prompts, option labels and details, order, defaults and conditions. Question IDs are unique within the form. Option IDs are unique within their question. Treat IDs as opaque, even when they look like labels or have punctuation.

Send `op` equal to `answer` with the usual command, conversation, generation, run, request and displayed request revision. Supply `answers` instead of a top-level `choiceId` or `text`. Each entry has a `questionId` and one or both of `optionIds` and `text`. Send questions and selected options in display order.

1. Evaluate `when` in order. Its `question` must name an earlier field. That field must be active and its current answer must contain one of `equals`. Compare exact option IDs or typed values. An inactive field contributes nothing to later conditions. Hide it and omit its answer.
2. Show defaults as editable initial values. Send the values the person confirmed. The helper never fills missing answers from defaults. Each active question needs one entry unless `required` is false. Omit unanswered optional fields. An explicit empty `answers` array can submit a form with no required active fields.
3. A single-choice field takes exactly one option ID or one text value. A pick-any field (`multi`) takes one or more distinct options, one text value, or both. Only `allowText` permits custom text. Preserve the submitted text exactly, including spaces. Check each submitted option ID and text value for at most 4096 UTF-8 bytes and no control characters other than tab and line feed. Apply this byte check in addition to JSON Schema validation. Violations get invalid parameters before admission. Never turn typed words into a selection, even if they match an ID. Refuse a route that cannot preserve the distinction.
4. Check the shape before admission. A malformed command, including repeated option IDs or mixed scalar and form fields, gets invalid parameters. Check the complete answer against the displayed revision before claiming it. A [well-shaped but invalid answer](fixtures/forms/refused.json) gets one refused receipt with `invalid_form` and no effect. This includes duplicate question IDs, unknown or out-of-order IDs, the wrong number of values, and missing or inactive fields. A scalar answer to a negotiated live form or a form answer to a live scalar request also gets `invalid_form`.

When custom text matches a Claude Code choice label after trimming surrounding spaces, keep the draft and ask the person to select that choice. The helper refuses it with “That text matches a choice. Select that choice instead.” Check this in the window before sending. Never silently replace the words with an option ID.

Claude Code accepts commas in pick-any labels and custom words. Its hook joins the parts with commas. Send them in full. A joined transcript cannot distinguish the original parts, so an ambiguous closure gives `closed_unknown` unless the hook acknowledged the submission.

## Claim, deliver and recover

- Compare a reused command ID against the entire frozen intent before comparing mutable state. Preserve field boundaries, option IDs and exact text. An identical replay returns the current receipt. Changed input under the same ID gives `command_id_reused` and leaves the original receipt intact. A different command racing the winner gets `already_claimed` while the claim stands.
- Any change to the ask, including a later option detail, condition, default, order, deadline or a new occurrence under a reused ID, changes its revision. Refuse a stale revision with `conflict` and `currentRev`. Recheck the full live ask and route under the answer lock immediately before handoff. [Withdraw an unsent answer](fixtures/forms/changed.json) with `request_changed` if the ask changed. If delivery may have begun, mark the old attempt uncertain. Never credit it to the new ask.
- Freeze the full answer for the winning submission. Commit the claim, receipt and single delivery effect together. Deliver once to the bound agent. Never send per-field commands, switch to keys after a failed call, or replay a partial interaction. A key route needs evidence for each step and the final submit. If the path cannot safely complete the form, leave it in the terminal.
- Only proof of this submission makes the receipt `applied`. Follow the [settlement rules](README.md#write-and-recover) for an independent closure. Compare the complete answer when known. Partial or ambiguous evidence gives `closed_unknown`. A form outcome can say `answered` without naming a scalar choice. Never echo the submitted values in receipts, errors or logs.
- After a lost reply read the receipt. For [uncertain delivery](fixtures/forms/uncertain.json), use `delivery.resolve` with `form: true`, the original command ID, current receipt revision and current conversation, generation, run, request and request revision. Verify that they name this form attempt. No retyping or replacement fields are allowed. `arrived` records a person's observation. It gives no agent proof. Refuse `send_again` with `answer_not_retained` when the input is gone, including after restart. Even with the input, refuse with `unsafe_retry` unless non-consumption can be proved.

## Reading a past answer

A workspace question item keeps selected option IDs in `answered` under their own field. The optional `answeredInWords` array names fields where the person also wrote text. Show “Answered in words” alongside any picks. An empty answer list alone only marks closure. A request containing a secret reports neither picks nor fields answered in words. History cannot prove who sent the reply.

## Lifetime of the answer

Keep the entered values on the submitting client until the receipt is applied or settled, including across reconnects. Keep them for correction on refusal or withdrawal. Never submit them automatically against a new revision.

The helper passes the frozen values in memory only to the winning call. Release them when the call returns. Keep only a digest of intent with a fresh random salt per command for replay, and a similarly protected digest for matching a complete answer if needed. Neither digest leaves the helper. Never write submitted answer text to the database, its journal, a transcript copy or logs. These rules cover scalar text replies too.

[After a helper restart](fixtures/forms/restart.json), a queued answer has not been sent. Withdraw it with `not_sent`, reopen the request if it is still current and tell the person to review and submit again. Once the dispatch claim committed, a crash can leave no proof of whether the call began. Treat that attempt as uncertain even if the agent still appears to be waiting. Consult the receipt and agent record before offering a decision.
