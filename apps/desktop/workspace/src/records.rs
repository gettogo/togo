//! The verified workspace contains full records, including every optional
//! field. Only the window sees append operations, never the on-disk copy.
use std::collections::{BTreeMap, BTreeSet};

use chrono::{DateTime, FixedOffset};
use serde::{Deserialize, Serialize};
use serde_json::{json, Value};

pub(crate) mod forms;
mod harness;
#[cfg(test)]
mod tests;
mod validate;

#[derive(Clone, Debug, Eq, Ord, PartialEq, PartialOrd, Serialize, Deserialize)]
pub(crate) struct Key {
    pub(crate) kind: String,
    pub(crate) id: String,
}

impl Key {
    fn read(row: &Value) -> Option<Self> {
        Some(Self {
            kind: nonempty(&row["kind"])?.into(),
            id: nonempty(&row["id"])?.into(),
        })
    }
}

pub(crate) type Rows = BTreeMap<Key, Value>;
const TEXT_LIMIT: usize = 65_536;

fn nonempty(v: &Value) -> Option<&str> {
    v.as_str().filter(|s| !s.is_empty())
}

fn timestamp(v: &Value) -> Option<DateTime<FixedOffset>> {
    let s = v.as_str()?;
    if s.as_bytes().get(10) != Some(&b'T') {
        return None;
    }
    DateTime::parse_from_rfc3339(s).ok()
}

fn position(row: &Value) -> Option<i64> {
    let s = row["position"].as_str()?;
    if s.len() > 19 || !s.bytes().all(|b| b.is_ascii_digit()) {
        return None;
    }
    s.parse().ok().filter(|n| *n > 0)
}

/// A bad row invalidates the old value for that key. Never pass its fields
/// through to the renderer, even if some of them were recoverable.
pub(crate) fn decode(row: Value) -> (Option<Key>, Value) {
    let key = Key::read(&row);
    let entry = match &key {
        Some(k) if nonempty(&row["rev"]).is_some() && validate::record(k, &row) => row,
        _ => json!({"kind": "unreadable", "key": key}),
    };
    (key, entry)
}

// Even a well-formed question is not a live offer if this helper did
// not agree to forms. Retire its previous entry just like a bad record.
pub(crate) fn legacy(rows: &mut Rows) {
    let first = Key {
        kind: "request".into(),
        id: String::new(),
    };
    for (key, row) in rows.range_mut(first..) {
        if key.kind != "request" {
            break;
        }
        if row.get("form").is_some() {
            *row = json!({"kind": "unreadable", "key": key});
        }
    }
}

// A missing identity cannot address any existing entry. The empty kind is
// reserved for storage and cannot alias an identity from the wire.
pub(crate) fn unidentified(rows: &Rows) -> Key {
    let mut ordinal = rows.len();
    next_unknown(rows, &mut ordinal)
}

fn next_unknown(rows: &Rows, ordinal: &mut usize) -> Key {
    loop {
        let key = Key {
            kind: String::new(),
            id: ordinal.to_string(),
        };
        *ordinal += 1;
        if !rows.contains_key(&key) {
            return key;
        }
    }
}

/// The complete inline text of a message that can have a Grow on the wire.
pub(crate) fn text(row: &Value) -> Option<&str> {
    if row["kind"] != "message" {
        return None;
    }
    if let Some(body) = row["body"].as_str() {
        return Some(body);
    }
    let item = &row["item"];
    match item["kind"].as_str()? {
        kind @ ("assistant" | "thinking") => item[kind]["text"].as_str(),
        _ => None,
    }
}

fn grow(base: &Value, delta: &Value, key: &Key) -> Option<(Value, Value)> {
    let prefix = text(base)?;
    let suffix = nonempty(&delta["text"])?;
    if base["state"] != "streaming"
        || base["rev"] != delta["previousRev"]
        || delta["offset"].as_u64()? != prefix.len() as u64
        || prefix.len() + suffix.len() > TEXT_LIMIT
    {
        return None;
    }
    let mut row = base.clone();
    let joined = Value::String(format!("{prefix}{suffix}"));
    if let Some(kind) = base["item"]["kind"].as_str() {
        if base["item"][kind]["partial"] != true {
            return None;
        }
        row["item"][kind]["text"] = joined;
    } else {
        row["body"] = joined;
    }
    row["rev"] = delta["rev"].clone();
    let change = json!({
        "key": key,
        "rev": delta["rev"],
        "from": prefix.encode_utf16().count(),
        "text": suffix,
    });
    Some((row, change))
}

/// Stage only touched rows. The caller publishes the cursor and all these
/// changes in one transaction. A point read supplies a full row, possibly
/// ahead of this event. Its cursor never becomes the stream cursor.
pub(crate) fn apply(
    rows: &mut Rows,
    cursor: &str,
    event: &Value,
    mut repair: impl FnMut(&str, &str) -> Option<Value>,
) -> Result<Vec<Value>, ()> {
    let next = nonempty(&event["cursor"]).ok_or(())?;
    let previous = nonempty(&event["previous"]).ok_or(())?;
    let remove = event["remove"].as_array().ok_or(())?;
    let put = event["put"].as_array().ok_or(())?;
    let appends: &[Value] = match event.get("append") {
        Some(Value::Array(entries)) if !entries.is_empty() => entries,
        Some(_) => return Err(()),
        None => &[],
    };
    if event.get("reset").is_some() || previous == next {
        return Err(());
    }
    if next == cursor {
        return Ok(Vec::new());
    }
    if previous != cursor {
        return Err(());
    }

    let mut changes = BTreeMap::new();
    let mut growth = Vec::new();
    for identity in remove {
        let key = Key::read(identity).ok_or(())?;
        if nonempty(&identity["rev"]).is_none() || changes.insert(key, None).is_some() {
            return Err(());
        }
    }
    let mut unknown = rows.len();
    for (index, raw) in put.iter().enumerate() {
        let (key, entry) = decode(raw.clone());
        if entry["kind"] == "unreadable" {
            eprintln!("Unreadable workspace entry at index {index}");
        }
        let key = key.unwrap_or_else(|| next_unknown(rows, &mut unknown));
        if changes.insert(key, Some(entry)).is_some() {
            return Err(());
        }
    }
    // Validate the entire set of operations before issuing a point read.
    let mut ids = BTreeSet::new();
    let mut pending = Vec::new();
    for delta in appends {
        let id = nonempty(&delta["id"]).ok_or(())?;
        let rev = nonempty(&delta["rev"]).ok_or(())?;
        nonempty(&delta["previousRev"]).ok_or(())?;
        let key = Key {
            kind: "message".into(),
            id: id.into(),
        };
        if changes.contains_key(&key) || !ids.insert(id) {
            return Err(());
        }
        let base = rows.get(&key).ok_or(())?;
        let conversation = nonempty(&base["conversationId"]).ok_or(())?;
        if base["rev"] != rev {
            pending.push((key, conversation, base, delta));
        }
    }
    for (key, conversation, base, delta) in pending {
        let entry = if let Some((row, change)) = grow(base, delta, &key) {
            growth.push(change);
            row
        } else {
            let row = repair(conversation, &key.id).ok_or(())?;
            let (got, row) = decode(row);
            // A previous repair can already be ahead of several events.
            // A fresh point read confirms that same row in this case.
            if got.as_ref() != Some(&key)
                || row["conversationId"] != conversation
                || row["rev"] == delta["previousRev"]
            {
                return Err(());
            }
            row
        };
        changes.insert(key, Some(entry));
    }
    for (key, entry) in changes {
        match entry {
            Some(row) => {
                rows.insert(key, row);
            }
            None => {
                rows.remove(&key);
            }
        }
    }
    Ok(growth)
}

/// Retain the recent page per chat and the records supporting work that
/// is still in progress. Do not infer a current message from a page end.
pub(crate) fn trim(rows: &mut Rows) {
    let mut windows = BTreeMap::<&str, Vec<(i64, &str)>>::new();
    let mut finished = BTreeMap::new();
    let mut messages = BTreeSet::new();
    let mut runs = BTreeSet::new();
    let mut requests = BTreeSet::new();
    for (key, row) in rows.iter() {
        let id = key.id.as_str();
        let chat = row["conversationId"].as_str().unwrap_or_default();
        let state = row["state"].as_str().unwrap_or_default();
        match row["kind"].as_str() {
            Some("conversation") => {
                messages.extend(nonempty(&row["latestMessageId"]));
                runs.extend(nonempty(&row["activeRunId"]));
            }
            Some("message") => {
                if let Some(pos) = position(row) {
                    windows.entry(chat).or_default().push((pos, id));
                }
                if matches!(state, "queued" | "streaming" | "uncertain") {
                    messages.insert(id);
                    runs.extend(nonempty(&row["runId"]));
                }
            }
            Some("run") => {
                if let Some(end) = timestamp(&row["endedAt"]) {
                    let order = (end, timestamp(&row["startedAt"]), id);
                    let last = finished.entry(chat).or_insert(order);
                    *last = (*last).max(order);
                } else {
                    runs.insert(id);
                    messages.extend(nonempty(&row["causeMessageId"]));
                }
            }
            Some("request") if matches!(state, "open" | "claimed" | "uncertain") => {
                requests.insert(id);
                runs.extend(nonempty(&row["runId"]));
            }
            Some("receipt") if matches!(state, "accepted" | "uncertain") => {
                messages.extend(nonempty(&row["messageId"]));
                runs.extend(nonempty(&row["runId"]));
            }
            Some("draft") => messages.extend(nonempty(&row["replyTo"])),
            _ => {}
        }
    }
    for mut window in windows.into_values() {
        window.sort_unstable();
        messages.extend(window.into_iter().rev().take(100).map(|(_, id)| id));
    }
    runs.extend(finished.into_values().map(|(_, _, id)| id));
    let mut expired = Vec::new();
    for (key, row) in rows.iter() {
        let keep = match row["kind"].as_str() {
            Some("run") => runs.contains(key.id.as_str()),
            Some("message") => {
                messages.contains(key.id.as_str())
                    || nonempty(&row["requestId"]).is_some_and(|id| requests.contains(id))
            }
            _ => true,
        };
        if !keep {
            expired.push(key.clone());
        }
    }
    for key in expired {
        rows.remove(&key);
    }
}
