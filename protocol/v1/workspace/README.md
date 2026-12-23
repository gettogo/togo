# Workspace stream

This optional extension uses the Protocol 1 frame limit and JSON-RPC envelopes. A client must offer `workspace.v1` in hello and see it returned. Repeat hello on a dedicated stream. Require the match there too, then open the workspace. Never send a workspace mutation over the legacy connection. A missing capability leaves the existing session protocol available.

## Read and resume

1. Call `workspace.open`. Bind the returned host and epoch to the verified connection. Apply the smaller negotiated frame size to the whole encoded envelope. Only use features and routes that both peers support.
2. Read every snapshot page with `workspace.read`. Keep the selection fixed and return the opaque `next` as `page`. All pages share a cursor. Pending requests, outstanding receipts, recent messages and shared drafts are part of the same snapshot.
3. Call `workspace.follow` with that cursor. Wait for acknowledgement. Apply each event's complete replacements and removals together with its cursor. Ignore exact replay. A predecessor mismatch or reset pauses writes until a new snapshot and receipt reconciliation.
4. Message positions are positive integers up to 9223372036854775807, encoded as at most 19 decimal digits. Compare numerically without converting through floating point. IDs, revisions and cursors are opaque. `before` and `after` exclude the supplied message. Without an anchor, start at the newest or oldest end respectively.
5. A message has inline `body` or a `bodyRef`. For the latter request `view: "body"` by message ID and revision. For a patch use change ID and revision. Join chunks in page order at one revision. Restart a stale read. Never enable a decision on partial data.

## Project labels and the last run

Group conversations by `projectId` within a host. The optional `projectName` is the final folder name from the host's session directory. Omit it if unknown or unsafe. Never use agent text or send the parent path for a label. Two projects can share a name. Keep both IDs and distinguish the labels locally. A missing name leaves the conversation title available. The `title` is the name a person gave the session, else the agent's own title for the conversation, else the subject of its first prompt (one line, cut near 60 characters, nothing shaped like a key), else the agent's name. A later title never replaces one higher in that order, and a subject does not change once set. A conversation whose beginning has not been read shows the subject of the first prompt known until then, and the first prompt's once that is read.

The optional `projectMark` is the project's mark and colour: `mark` names one of the sixteen marks (`atlas`, `harbor`, `ledger`, `meadow`, `portico`, `brook`, `loom`, `relay`, `quarry`, `petal`, `kite`, `grove`, `pulse`, `tide`, `frame`, `swiftlet`) and `tint` names the mark whose colour it is drawn in. They are names, not colours: each client draws them for its own theme. The helper gives a project its pair once, when it first records the project, and keeps it, so every device shows the same, and a restart, a new name or a new order changes nothing. Two projects with the same name have their own pairs. A new project takes a mark nobody uses, in its own colour; once all sixteen are in use, a pair nobody uses (each mark in turn, its colour seven marks further on in each round), and once all pairs are in use, the one used least. The command `project.mark` with `projectId`, `mark` and `tint` sets another pair; every conversation of the project changes with it. Without the field, or with a name the client does not know, show a neutral mark and do not guess one.

The optional `projectName` and `projectMark` on Protocol 1 sessions come from the same project as the current terminal conversation. They can appear in `session.list`, `events.subscribe` and session events without opening a workspace stream. Each session replaces both fields, so clear a missing value on a conversation switch or relaunch. A missing or unknown mark stays neutral. Project names are limited to 255 UTF-8 bytes.

A snapshot includes the most recently ended run of each conversation alongside its active run and any runs needed by pending requests. Each run appears once. Compare non-null `endedAt`, then `startedAt`, then the UTF-8 bytes of `id`, greatest first. Use the same rule after applying events. A new generation can have an older result beside it. Only the matching current generation and `activeRunId` identify live work.

Show the recorded result and end time for `completed`, `failed` or `stopped`. Other phases with an end time have no confirmed outcome. No ended run, including on an older helper, makes no claim about success. See [two projects and three outcomes](fixtures/30-projects.json).

## Write and recover

Persist the intent and its command ID before submitting. Authenticate first and check that ID within the epoch before comparing mutable preconditions. Identical intent returns the current receipt. Reusing an ID with another intent must leave the original receipt untouched. A missing reply calls for a receipt read. Never substitute another send path.

- A draft clear writes empty text at a new revision. A send consumes a specific draft revision or supplies inline content. A queued message may wait on an unanswered request. The receipt names that request until the target is safe.
- A single answer owns the displayed request revision. Recheck the whole request, answer, scope and deadline at dispatch. See [whole forms](forms.md) for the optional `forms.v1` feature. Never translate a permission into text.
- An accepted receipt acknowledges committed intent. Applied requires evidence of the requested effect. An uncertain receipt needs inspection. The decision `arrived` acknowledges the person's observation and leaves agent proof separate. `send_again` is a new attempt linked to the original command with the same frozen input. Require the original live decision and proof of non-consumption or native deduplication for any answer retry.
- If the replacement is uncertain too, resolve that attempt using its own ID and revision. Keep each link to the preceding attempt, the same message and its place in the queue. When proof for any earlier attempt beats the replacement claim, withdraw the unsent attempt and retain all receipts. Otherwise flag a possible duplicate and reconcile each attempt separately.
- An answer whose request the agent's record closed, with nothing tying the closure to this answer, ends `settled`: `closed_as_sent` when the record names the choice sent, `closed_otherwise` when it names another, `closed_unknown` when it names none or the request expired or was cancelled. `applied` stays the acknowledgement of this very answer; one that comes later upgrades `closed_as_sent` or `closed_unknown`, never `closed_otherwise`. A settled answer never becomes uncertain. An answered request carries `outcome` with `decision` (`allowed`, `denied` or `answered`) and `choiceId` only when the record or an acknowledgement names that choice; without either there is no outcome. `expired` and `cancelled` carry none. Example 28.
- A request with `responseMode` `terminal` can only be answered in the agent's terminal. This includes multiple questions and pick-any lists on streams without `forms.v1`, and questions whose choices are unknown. Show it with that said and offer no choice. An answer to it is refused with `terminal_only`. A conversation offers `answer` only while it has an open request that can be answered from here. An answer that lost to one from another client or the desk is refused with `answered_elsewhere`; nothing was sent. An answer to a request whose earlier answer may have reached the agent is refused with `answer_uncertain`: the request is still open and in doubt, and that earlier answer is resolved first. Example 29.
- A conversation the agent had not named yet keeps its id when it is named. If it turns out to be an older conversation resumed that no live agent serves, the newer one is merged into the older in one batch; two live agents on one conversation keep a conversation each: requests keep their ids, queued work, messages and an unsent draft move, and the newer record stays with `supersededBy` and no actions. A command naming it is refused with reason `conversation_merged`; the receipt's `supersededBy` names the conversation to repeat it in, as a new command. A draft typed in both stays in both. Examples 24 and 25.
- A conversation appears as soon as its session is known, with its state, actions and open requests, before its history is read. Its `history` says `loading` while older entries are still being read, oldest first, `complete` afterwards, `partial` when everything the helper reads is recorded and the agent's own record holds older entries (a client says they are in the terminal), or `unavailable` with a `historyReason`. It is a state, not a one-way step: a source found later can turn `complete` or `partial` back into `loading`. Entries present while `loading` are a correct beginning, never the newest: a client does not present the last of them as current. Open requests never depend on history. A record without the field says nothing about it. Examples 26 and 27.

## Conflicts

Only a negotiated stream may use these additional reasons under `-32006`.

| Reason | Recovery |
|---|---|
| `command_id_reused` | Inspect the original receipt. Never overwrite it. |
| `cursor_expired` | Restart the snapshot and follow sequence. |
| `page_expired` | Discard partial pages and repeat the selection. |
| `epoch_changed` | Reconnect and review outstanding local intents. Never replay into a different store history. |

## Fixtures

Each file holds ordered, unframed JSON objects. A trace can start on an already open stream or continue a preceding scenario. Match results by call ID, even with notifications between replies. The schema checks frame shapes. Authorization, correlation, feature negotiation, command identity and transactional effects require stateful checks. Examples 09 and 10 are alternative outcomes of the same race. The missing response in 03 is intentional.

## Display the existing conversation

For a harness entry, carry the full Protocol 1 `HarnessItem` in `message.item` instead of flattening it to a string. Keep its kind-specific body, parent, turn, anchor, images and source sequence. For plain authored text, including an untyped queued send, use `body` or a paged `bodyRef`. Supply exactly one of these three representations. Carry existing `HarnessStatus` in `conversation.status` when available, including model, mode, effort and usage. Preserve the engine's redaction and bounds before serialization. These include 64 KiB of item text, 4 KiB of tool output, 48 KiB per decoded inline image, 120 anchor runes and 200 title runes. Apply the negotiated frame bound as well.

An approval or question message must include the workspace `requestId`. Retain native linkage inside the harness item. Only the corresponding complete, current request record can enable a choice. Never infer authorization or an answer from the rendered item, its disappearance or a partial update.

Use Protocol 1 timestamps for `conversation.updatedAt`, `message.at`, `run.startedAt` and nullable `run.endedAt`. Use them for the Continue presentation, relative ages and elapsed time. Clock skew must never change message order, replay order, revision checks or command ownership.

## Inspecting a permission

For a command, read the text from `action.command` and the folder from `action.target`. For `file`, `url` and `text`, read the text from `action.target`. Preserve the original spaces and line breaks. Display control characters and invisible formatting marks as visible escapes. Do not parse the short question to recover a command.

- An agent can ask permission through its own question API. In that case `action.kind` stays `question` for delivery and `action.subjectKind` identifies the inspected command, file, URL or text. Use the same fields and display rules as above. A plain question has no subject kind. A reader that does not know a subject kind still shows the request, with its text as a summary of unknown completeness. Keep the scope of each choice visible, especially grants for future requests.
- An absent `action.source` means a summary of unknown completeness. A `screen` source is always a preview. A `hook` source identifies input reported by the agent. A `dialog` command was proven whole in the permission dialog. A `missing` target carries a warning in place of unavailable text.
- With a source, the helper masks sensitive text first, then retains up to 16 KiB of UTF-8 without splitting a character. `redacted` reports masking. `omittedBytes` counts bytes dropped from the end of the masked text. The defaults are false and zero. Show both warnings when both apply. A zero count does not say how much a screen left out.
- On a stream with `forms.v1`, each choice of a permission has a `role`: `allow`, `deny`, or `other` for a choice that may do either. Only `deny` is certain to grant nothing. Never read a role from a label. An older stream gets no roles.
- A permission not shown whole takes only a deny: its `source` is `missing`, `omittedBytes` is above zero, or `redacted` is set and the text is only the marker `[redacted]`. The helper offers only its `deny` choices and refuses any other answer, whatever the client sends. Without a deny to offer, the request stays in the terminal. A text with a part hidden and nothing omitted can be answered. Show the `redacted` warning before the answer. See the [permission example](fixtures/permissions/whole.json).
- On a stream with `forms.v1`, an open request that cannot be answered from here as things are has `unanswerable`: a sentence for a person that says why and where to answer. Its `responseMode` is then always `terminal`. Show the reason and offer nothing. Both can change while the request stays open: it turns `live`, without a reason, once it can be answered. A `live` request always takes at least one of its listed choices, or its form. See the [example](fixtures/permissions/unanswerable.json).
- Treat the subject kind, text and all inspection fields as part of the request revision. They grant no authority to answer. Never substitute a preview for the helper’s separate check of the live dialog.

## Streaming and unreadable entries

Coalesce partial text per message to at most one update per 250 ms. Flush the complete record immediately at completion, interruption or a change of shape. Snapshots and single-message reads always return full records. Emit `append` on events only for a growing streaming text body, assistant text or thinking text. Each tail names the message ID, exact previous revision, new revision, prior UTF-8 byte count in `offset` and nonempty text. Do not include the same ID in multiple parts of one batch. The workspace append replaces the legacy partial-tail encoding. Never nest `appendFrom` inside a full item.

Ignore an already applied revision. Otherwise append only at the expected revision and byte offset, within the text bound. If any check fails or the base is missing, replace from `workspace.read` with `view: "message"`, conversation ID and message ID. Keep the batch pending until repaired or persist a repair marker with the cursor. A newer snapshot may supersede a pending repair. Do not append text twice or move the stream cursor to a point-read cursor.

Decode each entry independently. On an unknown kind or damaged record, keep a local unreadable placeholder with every recoverable identity field, log only the index and persist the batch cursor with the good siblings. Replace the old value with the placeholder. An unreadable request disables all matching answers and never counts as answered. If identity cannot be recovered, disable affected decisions for the scope until refreshed. A corrupt envelope or broken cursor chain still requires stream recovery.

Fixture 21 covers all twelve harness kinds. Fixtures 22 and 23 exercise a two-byte character and full-record recovery. The deliberately malformed input in `receive/mixed.json` is a receiver test, excluded from valid producer examples.

### Message delivery

- A slash or shell command can leave no transcript entry. After a successful terminal submission, return a final `settled` receipt with `reason: sent_only` and the message ID (fixture 31). Enter alone cannot prove agent intake. A retry reads the receipt without typing again. A crash before recording the result leaves the claim uncertain.
- Restore an unclaimed queue only with the same live agent, conversation, generation and continuous ownership of input. Returning input to version 1 after storage loss retires that ownership. On recovery withdraw the unclaimed messages visibly. Keep an unproven claim uncertain.
- Stop targets a specific run. No queued send depends on that run. Leave the queue in order for the next safe opportunity. A replay or a late Stop for an ended run cannot interrupt its successor.
