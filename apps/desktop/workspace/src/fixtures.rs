//! Replay recorded calls and replies in order. Only a typed desktop read
//! can reach the encoder here. No fixture opens a socket.
use crate::records::{self, Key, Rows};
use crate::wire::{self, Error, Incoming, Read};
use serde_json::{json, Value};
use std::collections::BTreeMap;
use std::path::PathBuf;

mod outcomes;

fn protocol() -> PathBuf {
    PathBuf::from(env!("CARGO_MANIFEST_DIR")).join("../../../protocol/v1/workspace")
}

pub(crate) fn fixture(name: &str) -> Value {
    let bytes = std::fs::read(protocol().join(name)).expect("workspace fixture");
    serde_json::from_slice(&bytes).expect("fixture JSON")
}

fn identity(kind: &str, id: &str) -> Key {
    Key {
        kind: kind.into(),
        id: id.into(),
    }
}

fn read_for(call: &Value) -> Option<Read> {
    if call["method"] != "workspace.read" {
        return None;
    }
    let p = &call["params"];
    let page = p["page"].as_str().map(String::from);
    match p["view"].as_str()? {
        "snapshot" => Some(Read::Snapshot { page }),
        "messages" if p["direction"] == "before" => Some(Read::Older {
            conversation: p["conversationId"].as_str()?.into(),
            before: p["messageId"].as_str()?.into(),
            page,
        }),
        "message" => Some(Read::Message {
            conversation: p["conversationId"].as_str()?.into(),
            id: p["messageId"].as_str()?.into(),
        }),
        "body" => Some(Read::Body {
            id: p["messageId"].as_str()?.into(),
            rev: p["messageRev"].as_str()?.into(),
            page,
        }),
        "patch" => Some(Read::Patch {
            id: p["changeId"].as_str()?.into(),
            rev: p["changeRev"].as_str()?.into(),
            page,
        }),
        _ => None,
    }
}

#[derive(Default)]
struct Calls {
    reads: usize,
    commands: usize,
    receipts: usize,
}

impl Calls {
    fn inspect(&mut self, call: &Value, id: u64) {
        let view = call["params"]["view"].as_str();
        match (call["method"].as_str(), view) {
            (Some("workspace.command"), _) => self.commands += 1,
            (Some("workspace.read"), Some("receipt")) => self.receipts += 1,
            (Some("workspace.read"), _) => {
                let encoded = wire::encode_read(read_for(call).expect("desktop read"), id).unwrap();
                assert_eq!(&encoded, call);
                self.reads += 1;
                return;
            }
            (Some("hello" | "workspace.open" | "workspace.follow"), _) => return,
            _ => panic!("unknown call in trace"),
        }
        // These calls cannot be encoded as reads. They must also
        // fail as incoming frames, even with a matching pending id.
        assert!(read_for(call).is_none());
        assert!(wire::decode(&serde_json::to_vec(call).unwrap(), Some(id), true).is_err());
    }
}

#[derive(Default)]
struct Trace {
    rows: Rows,
    cursor: String,
    next: Value,
    body: String,
    older: Vec<Value>,
    // Keep recorded replies separate. Reading a receipt or body changes
    // neither the verified copy nor its stream cursor.
    replies: BTreeMap<u64, Value>,
    errors: BTreeMap<u64, Error>,
    grow: Vec<Value>,
    reset: Option<String>,
    waiting: Option<Value>,
}

impl Trace {
    fn row(&self, kind: &str, id: &str) -> &Value {
        &self.rows[&identity(kind, id)]
    }

    fn event(&mut self, event: Value) {
        if let Some(reset) = event["reset"].as_str() {
            assert!(records::apply(&mut self.rows, &self.cursor, &event, |_, _| None).is_err());
            self.reset = Some(reset.to_owned());
            return;
        }
        // Some traces begin in the middle of an already followed stream.
        if self.cursor.is_empty() {
            self.cursor = event["previous"].as_str().unwrap().into();
        }
        let grow = records::apply(&mut self.rows, &self.cursor, &event, |_, _| {
            panic!("unexpected repair")
        })
        .expect("valid event");
        for row in event["put"].as_array().unwrap() {
            let key = identity(row["kind"].as_str().unwrap(), row["id"].as_str().unwrap());
            assert_eq!(&self.rows[&key], row);
        }
        for removal in event["remove"].as_array().unwrap() {
            assert!(!self.rows.contains_key(&identity(
                removal["kind"].as_str().unwrap(),
                removal["id"].as_str().unwrap()
            )));
        }
        records::trim(&mut self.rows);
        self.grow.extend(grow);
        self.cursor = event["cursor"].as_str().unwrap().into();
    }

    fn reply(&mut self, call: &Value, result: &Value) {
        let id = call["id"].as_u64().unwrap();
        self.replies.insert(id, result.clone());
        let p = &call["params"];
        match call["method"].as_str().unwrap() {
            "hello" => assert_eq!(result["protocol"], 1),
            "workspace.open" => {
                assert!(result["epoch"].is_string() && result["hostId"].is_string())
            }
            "workspace.follow" => {
                assert!(self.next.is_null());
                assert_eq!(result["after"], p["after"]);
                if !self.cursor.is_empty() {
                    assert_eq!(self.cursor, result["after"].as_str().unwrap());
                }
                self.cursor = result["after"].as_str().unwrap().into();
            }
            "workspace.command" | "workspace.read" if result["kind"] == "receipt" => {
                let (key, value) = records::decode(result.clone());
                assert_eq!(&value, result);
                assert_eq!(key.unwrap().kind, "receipt");
                assert_eq!(result["id"], p["commandId"]);
            }
            "workspace.read" => self.page(p, result),
            _ => panic!("unexpected reply for {id}"),
        }
    }

    fn page(&mut self, params: &Value, page: &Value) {
        let cursor = page["cursor"].as_str().unwrap();
        let items = page["items"].as_array().unwrap();
        assert_eq!(params["page"], self.next);
        self.next = page["next"].clone();
        match params["view"].as_str().unwrap() {
            "snapshot" => {
                assert!(self.cursor.is_empty() || self.cursor == cursor);
                self.cursor = cursor.into();
                for entry in items {
                    let (key, row) = records::decode(entry.clone());
                    assert_eq!(&row, entry);
                    assert!(self.rows.insert(key.unwrap(), row).is_none());
                }
                if self.next.is_null() {
                    records::trim(&mut self.rows);
                }
            }
            "message" => {
                let event = self.waiting.take().unwrap();
                assert_eq!(items.len(), 1);
                let mut count = 0;
                let grow = records::apply(&mut self.rows, &self.cursor, &event, |chat, msg| {
                    count += 1;
                    assert_eq!(params["conversationId"], chat);
                    assert_eq!(params["messageId"], msg);
                    Some(items[0].clone())
                })
                .unwrap();
                assert!(grow.is_empty());
                assert_eq!(count, 1);
                self.cursor = event["cursor"].as_str().unwrap().into();
            }
            "messages" => {
                for entry in items {
                    let (_, row) = records::decode(entry.clone());
                    assert_eq!(row["kind"], "message");
                    assert_ne!(row["id"], params["messageId"]);
                    assert_eq!(row["conversationId"], params["conversationId"]);
                    self.older.push(row);
                }
            }
            "body" => {
                let message = self.row("message", params["messageId"].as_str().unwrap());
                assert_eq!(message["rev"], params["messageRev"]);
                for item in items {
                    assert_eq!(item["kind"], "body");
                    self.body.push_str(item["text"].as_str().unwrap());
                }
            }
            "patch" => {
                assert_eq!(items.len(), 1);
                assert_eq!(items[0], json!({"kind":"patch", "text":"+line\n"}));
            }
            _ => panic!("unexpected page"),
        }
    }
}

fn replay(number: usize, frames: &[Value], counts: &mut Calls) -> Trace {
    let mut trace = Trace::default();
    let mut calls = BTreeMap::new();
    for frame in frames {
        let id = frame["id"].as_u64();
        if let Some(id) = id.filter(|_| frame.get("method").is_some()) {
            counts.inspect(frame, id);
            assert!(calls.insert(id, frame).is_none());
            continue;
        }
        let bytes = serde_json::to_vec(frame).unwrap();
        match wire::decode(&bytes, id, true).expect("valid incoming envelope") {
            Incoming::Event(event) if number == 23 => {
                // This cache missed the earlier suffix. Keep the event
                // pending while the point read travels in both directions.
                let seed = fixture("fixtures/22-append.json");
                trace.event(seed["frames"][0]["params"].clone());
                trace.cursor = "p82".into();
                trace.waiting = Some(event);
            }
            Incoming::Event(event) => trace.event(event),
            Incoming::Reply(reply) => {
                let id = id.unwrap();
                let call = calls.remove(&id).expect("reply to recorded call");
                match reply {
                    Ok(result) => trace.reply(call, &result),
                    Err(error) => {
                        trace.errors.insert(id, error);
                    }
                }
            }
        }
    }
    if number == 3 {
        // The missing reply is the point of this trace.
        assert_eq!(calls.remove(&4).unwrap()["params"]["commandId"], "k2");
    }
    assert!(calls.is_empty() && trace.waiting.is_none() && trace.next.is_null());
    trace
}

#[test]
fn receive_every_workspace_trace_in_wire_order() {
    let mut files: Vec<_> = std::fs::read_dir(protocol().join("fixtures"))
        .unwrap()
        .map(|entry| entry.unwrap().file_name().into_string().unwrap())
        .filter(|name| name.ends_with(".json"))
        .collect();
    files.sort();
    assert_eq!(files.len(), 31);
    let mut counts = Calls::default();
    for (index, file) in files.iter().enumerate() {
        let number = index + 1;
        assert!(file.starts_with(&format!("{number:02}-")));
        eprintln!("workspace fixture {file}");
        let data = fixture(&format!("fixtures/{file}"));
        let trace = replay(number, data["frames"].as_array().unwrap(), &mut counts);
        outcomes::check(number, &trace);
    }
    assert_eq!(counts.reads, 14);
    assert_eq!(counts.commands, 24);
    assert_eq!(counts.receipts, 6);
}

#[test]
fn bad_entries_replace_only_their_own_rows_in_a_mixed_event() {
    let bytes = serde_json::to_vec(&fixture("receive/mixed.json")).unwrap();
    let Incoming::Event(event) = wire::decode(&bytes, None, true).unwrap() else {
        panic!("expected a workspace event");
    };
    let snapshot = fixture("fixtures/07-snapshot.json");
    let request = &snapshot["frames"][3]["result"]["items"][0];
    let mut rows = Rows::from([(identity("request", "q2"), request.clone())]);
    let grow = records::apply(&mut rows, "p70", &event, |_, _| None).unwrap();
    assert!(grow.is_empty());
    assert_eq!(rows.len(), 5);
    for (kind, id) in [
        ("future", "unknown"),
        ("request", "q2"),
        ("message", "rich14"),
    ] {
        let key = identity(kind, id);
        assert_eq!(rows[&key], json!({"kind":"unreadable","key":key}));
    }
    assert_eq!(
        rows[&identity("message", "rich2")]["item"]["assistant"]["text"],
        "Done"
    );
    assert_eq!(
        rows[&identity("message", "rich4")]["item"]["tool"]["files"][0]["added"],
        2
    );
}
