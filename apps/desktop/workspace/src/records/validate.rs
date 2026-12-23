//! Validate received records without projecting them onto a smaller model.
//! A new optional field survives storage and is visible to the window.
use super::{harness, nonempty, position, timestamp, Key};
use serde_json::Value;
use std::collections::BTreeSet;

pub(super) fn optional(row: &Value, key: &str, check: impl FnOnce(&Value) -> bool) -> bool {
    match row.get(key) {
        Some(v) => check(v),
        None => true,
    }
}

pub(super) fn member(v: &Value, allowed: &[&str]) -> bool {
    v.as_str().is_some_and(|s| allowed.contains(&s))
}

fn required(row: &Value, fields: &[&str]) -> bool {
    fields.iter().all(|name| nonempty(&row[*name]).is_some())
}

fn references(row: &Value, fields: &[&str]) -> bool {
    fields
        .iter()
        .all(|name| optional(row, name, |v| nonempty(v).is_some()))
}

fn ids(values: &Value) -> bool {
    let mut seen = BTreeSet::new();
    values.as_array().is_some_and(|list| {
        list.iter()
            .all(|v| nonempty(v).is_some_and(|id| seen.insert(id)))
    })
}

pub(super) fn record(key: &Key, row: &Value) -> bool {
    match key.kind.as_str() {
        "conversation" => conversation(row),
        "message" => message(row),
        "request" => request(row),
        "receipt" => receipt(row),
        "run" => {
            required(row, &["conversationId", "generation"])
                && references(row, &["causeMessageId", "reason"])
                && timestamp(&row["startedAt"]).is_some()
                && row
                    .get("endedAt")
                    .is_some_and(|v| v.is_null() || timestamp(v).is_some())
                && member(
                    &row["phase"],
                    &[
                        "starting",
                        "running",
                        "waiting",
                        "stopping",
                        "completed",
                        "stopped",
                        "failed",
                        "unknown",
                    ],
                )
        }
        "draft" => {
            required(row, &["conversationId"])
                && row["text"].is_string()
                && references(row, &["replyTo"])
                && optional(row, "attachmentIds", ids)
        }
        "change" => required(
            row,
            &[
                "conversationId",
                "runId",
                "base",
                "head",
                "path",
                "patchRef",
            ],
        ),
        "assignment" => {
            required(
                row,
                &["parentRunId", "childConversationId", "generation", "state"],
            ) && references(row, &["childRunId", "resultMessageId"])
        }
        _ => false,
    }
}

fn conversation(v: &Value) -> bool {
    required(v, &["projectId", "agent", "generation"])
        && v["title"].is_string()
        && timestamp(&v["updatedAt"]).is_some()
        && member(&v["route"], &["terminal", "direct"])
        && (v["route"] != "direct" || v.get("sessionId").is_none())
        && member(
            &v["availability"],
            &["online", "offline", "ended", "unknown"],
        )
        && ids(&v["actions"])
        && references(
            v,
            &[
                "sessionId",
                "activeRunId",
                "latestMessageId",
                "readThroughId",
                "historyReason",
            ],
        )
        && optional(v, "supersededBy", |id| {
            nonempty(id).is_some()
                && id != &v["id"]
                && v["availability"] == "ended"
                && v["actions"].as_array().is_some_and(Vec::is_empty)
        })
        && optional(v, "history", |h| {
            member(h, &["loading", "complete", "partial", "unavailable"])
        })
        && (v["history"] == "unavailable") == v.get("historyReason").is_some()
        && optional(v, "status", harness::status)
        && optional(v, "projectName", |name| {
            nonempty(name).is_some_and(|name| {
                name.chars().count() <= 255
                    && !name
                        .chars()
                        .any(|c| c.is_ascii_control() || matches!(c, '/' | '\\'))
            })
        })
}

fn message(v: &Value) -> bool {
    let representations = ["body", "bodyRef", "item"];
    required(v, &["conversationId", "author"])
        && timestamp(&v["at"]).is_some()
        && position(v).is_some()
        && member(
            &v["state"],
            &[
                "queued",
                "streaming",
                "complete",
                "withdrawn",
                "interrupted",
                "uncertain",
            ],
        )
        && references(v, &["requestId", "runId", "commandId", "bodyRef", "reason"])
        && (v.get("reason").is_none()
            || (v["state"] == "withdrawn" && v["author"] == "user" && v.get("commandId").is_some()))
        && optional(v, "attachmentIds", ids)
        && representations
            .iter()
            .filter(|name| v.get(**name).is_some())
            .count()
            == 1
        && optional(v, "body", Value::is_string)
        && optional(v, "item", |it| {
            harness::item(it)
                && (!member(&it["kind"], &["approval", "question"]) || v.get("requestId").is_some())
        })
}

fn request(v: &Value) -> bool {
    let action = &v["action"];
    required(v, &["conversationId", "generation", "runId", "question"])
        && required(action, &["kind", "target"])
        && references(action, &["command"])
        && (action["kind"] != "command" || action.get("command").is_some())
        && member(
            &v["state"],
            &[
                "open",
                "claimed",
                "answered",
                "expired",
                "cancelled",
                "uncertain",
            ],
        )
        && member(&v["responseMode"], &["live", "message", "terminal"])
        && optional(v, "expiresAt", |at| {
            timestamp(at).is_some() && at.as_str().is_some_and(|s| s.ends_with('Z'))
        })
        && references(v, &["commandId"])
        && optional(v, "unanswerable", |reason| {
            v["state"] == "open" && nonempty(reason).is_some()
        })
        && if v.get("form").is_some() {
            super::forms::valid(v)
        } else {
            scalar(v)
        }
}

fn scalar(v: &Value) -> bool {
    let Some(choices) = v["choices"].as_array() else {
        return false;
    };
    let mut offered = BTreeSet::new();
    !choices.is_empty()
        && choices.iter().all(|choice| {
            nonempty(&choice["id"]).is_some_and(|id| offered.insert(id))
                && nonempty(&choice["label"]).is_some()
                && optional(choice, "detail", |detail| nonempty(detail).is_some())
                && optional(choice, "acceptsText", Value::is_boolean)
                && optional(choice, "role", |role| {
                    member(role, &["allow", "deny", "other"])
                })
        })
        && optional(v, "outcome", |outcome| {
            v["state"] == "answered"
                && member(&outcome["decision"], &["answered", "allowed", "denied"])
                && optional(outcome, "choiceId", |id| {
                    id.as_str().is_some_and(|id| offered.contains(id))
                })
        })
}

fn receipt(v: &Value) -> bool {
    let state = &v["state"];
    let reason = &v["reason"];
    if (reason == "conversation_merged" || v.get("supersededBy").is_some())
        && (state != "refused"
            || reason != "conversation_merged"
            || !required(v, &["conversationId", "supersededBy"])
            || v["supersededBy"] == v["conversationId"])
    {
        return false;
    }
    if (state == "settled" || reason == "sent_only")
        && (state != "settled"
            || !member(
                reason,
                &[
                    "closed_as_sent",
                    "closed_otherwise",
                    "closed_unknown",
                    "sent_only",
                ],
            )
            || (reason == "sent_only"
                && (v.get("messageId").is_none() || v.get("requestId").is_some())))
    {
        return false;
    }
    member(
        state,
        &[
            "accepted",
            "applied",
            "refused",
            "withdrawn",
            "uncertain",
            "settled",
        ],
    ) && references(
        v,
        &[
            "conversationId",
            "generation",
            "reason",
            "currentRev",
            "runId",
            "requestId",
            "messageId",
            "draftId",
            "originalCommandId",
            "resolutionCommandId",
            "blockingRequestId",
        ],
    ) && (!member(state, &["refused", "uncertain"]) || nonempty(reason).is_some())
        && v.get("resolution").is_some() == v.get("resolutionCommandId").is_some()
        && optional(v, "resolution", |r| member(r, &["arrived", "send_again"]))
        && optional(v, "holdReason", |r| {
            state == "accepted"
                && member(
                    r,
                    &[
                        "request_pending",
                        "delivery_unknown",
                        "busy",
                        "input_unavailable",
                    ],
                )
        })
        && (v["holdReason"] == "request_pending") == v.get("blockingRequestId").is_some()
}
