//! Harness payloads nested in workspace records. Keep the item intact,
//! including its original sequence number, timestamps and source links.
use super::validate::{member, optional};
use super::{nonempty, timestamp, TEXT_LIMIT};
use serde_json::Value;

const KINDS: &[&str] = &[
    "user",
    "assistant",
    "thinking",
    "tool",
    "turn",
    "approval",
    "question",
    "plan",
    "agent",
    "background",
    "notice",
    "shell",
];

fn strings(v: &Value, keys: &[&str]) -> bool {
    keys.iter().all(|key| v[*key].is_string())
}

fn optional_strings(v: &Value, keys: &[&str]) -> bool {
    keys.iter().all(|key| optional(v, key, Value::is_string))
}

fn array(v: &Value, valid: impl Fn(&Value) -> bool) -> bool {
    v.as_array().is_some_and(|items| items.iter().all(valid))
}

fn percent(v: &Value) -> bool {
    v.as_f64().is_some_and(|x| (0.0..=100.0).contains(&x))
}

pub(super) fn status(v: &Value) -> bool {
    v.is_object()
        && optional_strings(v, &["model", "mode", "effort"])
        && optional(v, "contextPercent", percent)
        && optional(v, "costUsd", |x| x.as_f64().is_some_and(|n| n >= 0.0))
        && optional(v, "meters", |meters| {
            array(meters, |meter| {
                strings(meter, &["id", "label"])
                    && percent(&meter["percent"])
                    && optional(meter, "resetsAt", |at| timestamp(at).is_some())
            })
        })
        && optional(v, "facts", |facts| {
            array(facts, |f| strings(f, &["label", "value"]))
        })
        && optional(v, "actions", |actions| {
            array(actions, |action| {
                strings(action, &["id", "label"])
                    && member(&action["role"], &["normal", "primary", "destructive"])
                    && optional(action, "confirm", Value::is_string)
                    && optional(action, "args", |v| {
                        v.as_object().is_some_and(|args| args.len() <= 16)
                    })
            })
        })
}

pub(super) fn item(it: &Value) -> bool {
    let Some(kind) = it["kind"].as_str() else {
        return false;
    };
    nonempty(&it["id"]).is_some_and(|id| id.chars().count() <= 128)
        && it["seq"].as_u64().is_some_and(|n| n > 0)
        && timestamp(&it["at"]).is_some()
        && optional_strings(it, &["turnId", "parent"])
        && optional(it, "anchor", |a| {
            a["epoch"].is_string()
                && a["bytes"].is_u64()
                && a["line"].is_u64()
                && optional(a, "needle", |n| {
                    n.as_str().is_some_and(|s| s.chars().count() <= 120)
                })
        })
        && KINDS.iter().all(|k| *k == kind || it.get(*k).is_none())
        && it[kind].is_object()
        && body(kind, &it[kind])
}

fn body(kind: &str, b: &Value) -> bool {
    match kind {
        "assistant" | "thinking" => {
            b["partial"].is_boolean()
                && b["text"].as_str().is_some_and(|s| s.len() <= TEXT_LIMIT)
                && b.get("appendFrom").is_none()
        }
        "user" => {
            b["text"].as_str().is_some_and(|s| s.len() <= TEXT_LIMIT)
                && b["queued"].is_boolean()
                && optional(b, "withdrawn", Value::is_boolean)
                && member(&b["source"], &["phone", "desk", "unknown"])
                && optional(b, "images", images)
        }
        "tool" => {
            timed(b)
                && strings(b, &["callId", "name"])
                && b["title"]
                    .as_str()
                    .is_some_and(|s| s.chars().count() <= 200)
                && member(
                    &b["category"],
                    &[
                        "read", "edit", "write", "search", "shell", "web", "agent", "mcp", "other",
                    ],
                )
                && optional(b, "subject", subject)
                && optional(b, "output", output)
                && optional(b, "exitCode", exit_code)
                && optional(b, "images", images)
                && optional(b, "files", |files| {
                    array(files, |file| {
                        file["path"].is_string()
                            && file["added"].is_u64()
                            && file["removed"].is_u64()
                    })
                })
        }
        "turn" => timed(b) && b["steps"].is_u64() && b["filesChanged"].is_u64(),
        "shell" => {
            timed(b)
                && b["command"].is_string()
                && b.get("exitCode").is_some_and(exit_code)
                && optional(b, "cwd", Value::is_string)
                && optional(b, "output", output)
        }
        "agent" => {
            timed(b)
                && strings(b, &["agentId", "name"])
                && optional_strings(b, &["role", "summary"])
        }
        "background" => {
            timed(b)
                && strings(b, &["jobId", "title"])
                && member(&b["kind"], &["shell", "server", "exec", "job"])
                && optional(b, "command", Value::is_string)
        }
        "approval" => {
            nonempty(&b["requestId"]).is_some()
                && optional(b, "resolved", |v| {
                    member(v, &["phone", "desk", "expired", "gone"])
                })
                && optional(b, "owner", Value::is_string)
        }
        "question" => {
            b["questions"].as_array().is_some_and(|qs| {
                if !qs.iter().any(|q| q["secret"] == true) {
                    return qs.iter().all(question);
                }
                // A private answer must never reach the on-disk copy.
                b["answerable"] == false
                    && super::forms::valid_questions(qs, true)
                    && optional(b, "answeredInWords", |v| {
                        v.as_array().is_some_and(Vec::is_empty)
                    })
                    && optional(b, "answered", |v| {
                        v.as_object().is_some_and(|a| {
                            a.values().all(|v| v.as_array().is_some_and(Vec::is_empty))
                        })
                    })
            }) && optional(b, "answerable", Value::is_boolean)
                && optional(b, "requestId", Value::is_string)
                && optional(b, "answered", |v| {
                    v.as_object()
                        .is_some_and(|a| a.values().all(|v| array(v, Value::is_string)))
                })
        }
        "plan" => {
            b["done"].is_u64() && b["total"].is_u64() && optional(b, "current", Value::is_string)
        }
        "notice" => {
            b["text"].is_string()
                && member(&b["level"], &["info", "warning", "error"])
                && member(
                    &b["code"],
                    &[
                        "compacted",
                        "model",
                        "mode",
                        "rate_limit",
                        "error",
                        "resumed",
                        "interrupted",
                        "fallback",
                        "continued",
                        "ended",
                    ],
                )
                && optional(b, "reason", |v| {
                    member(
                        v,
                        &[
                            "auth",
                            "provider_unreachable",
                            "rate_limit",
                            "model_not_found",
                            "context_overflow",
                            "crashed",
                            "refused",
                            "other",
                        ],
                    )
                })
        }
        _ => false,
    }
}

fn exit_code(v: &Value) -> bool {
    v.is_null() || v.is_i64()
}

fn output(v: &Value) -> bool {
    v.as_str().is_some_and(|s| s.len() <= 4096)
}

fn images(v: &Value) -> bool {
    v.as_array().is_some_and(|images| images.len() <= 10)
        && array(v, |image| {
            image.is_object()
                && optional_strings(image, &["path", "mediaType"])
                && optional(image, "bytes", Value::is_u64)
                && optional(image, "data", |s| {
                    s.as_str().is_some_and(|s| s.len() <= 65_536)
                })
        })
}

fn timed(b: &Value) -> bool {
    timestamp(&b["startedAt"]).is_some()
        && b.get("endedAt")
            .is_some_and(|v| v.is_null() || timestamp(v).is_some())
        && member(
            &b["state"],
            &[
                "running",
                "waiting",
                "ok",
                "failed",
                "denied",
                "cancelled",
                "interrupted",
                "idle",
                "pending",
                "active",
                "done",
                "skipped",
            ],
        )
}

pub(super) fn question(q: &Value) -> bool {
    strings(q, &["id", "prompt"])
        && q["multi"].is_boolean()
        && q["allowText"].is_boolean()
        && optional(q, "required", Value::is_boolean)
        && optional(q, "secret", Value::is_boolean)
        && optional(q, "header", Value::is_string)
        && optional(q, "default", |v| array(v, Value::is_string))
        && optional(q, "when", |v| {
            v["question"].is_string() && array(&v["equals"], Value::is_string)
        })
        && array(&q["options"], |c| {
            c["id"].is_string()
                && c["label"]
                    .as_str()
                    .is_some_and(|s| s.chars().count() <= 200)
                && optional(c, "detail", Value::is_string)
        })
}

fn subject(v: &Value) -> bool {
    v.is_null()
        || (member(&v["kind"], &["command", "file", "url", "text"])
            && nonempty(&v["text"]).is_some_and(|t| {
                t.chars().count() <= 1024 && !t.chars().any(|c| c.is_control() && c != '\n')
            }))
}
