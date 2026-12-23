use super::*;
use crate::fixtures::fixture;

fn key(kind: &str, id: &str) -> Key {
    Key {
        kind: kind.into(),
        id: id.into(),
    }
}

fn sample() -> Value {
    fixture("fixtures/22-append.json")["frames"][0]["params"]["put"][0].take()
}

fn seed(v: Value) -> Rows {
    let (id, row) = decode(v);
    assert_ne!(row["kind"], "unreadable");
    Rows::from([(id.unwrap(), row)])
}

fn no_read(_: &str, _: &str) -> Option<Value> {
    panic!("unexpected repair")
}

#[test]
fn only_a_withdrawn_prompt_has_a_refusal_reason() {
    let mut prompt = json!({
        "kind":"message","id":"m","rev":"2","conversationId":"c","position":"1",
        "at":"2026-12-16T10:00:00Z","author":"user","commandId":"k","body":"hello",
        "state":"withdrawn","reason":"Check the input.","future":true
    });
    assert_eq!(decode(prompt.clone()).1, prompt);
    for (field, value) in [
        ("reason", json!("")),
        ("reason", json!(false)),
        ("state", json!("complete")),
        ("author", json!("agent")),
    ] {
        let mut bad = prompt.clone();
        bad[field] = value;
        assert_eq!(decode(bad).1["kind"], "unreadable");
    }
    prompt.as_object_mut().unwrap().remove("commandId");
    assert_eq!(decode(prompt).1["kind"], "unreadable");
}

#[test]
fn append_counts_wire_bytes_and_window_utf16_units_separately() {
    let mut row = sample();
    row["item"]["assistant"]["text"] = json!("😺e");
    let mut rows = seed(row);
    let mut event = fixture("fixtures/22-append.json")["frames"][1]["params"].take();
    let delta = &mut event["append"][0];
    delta["offset"] = json!(5);
    delta["text"] = json!("\u{301}");
    delta["rev"] = json!("opaque");
    let msg = key("message", "rich13");
    let changes = apply(&mut rows, "p81", &event, no_read).unwrap();
    assert_eq!(
        changes,
        vec![json!({"key":msg, "rev":"opaque", "from":3, "text":"\u{301}"})]
    );
    assert_eq!(text(&rows[&msg]), Some("😺e\u{301}"));
    assert_eq!(rows[&msg]["item"]["seq"], 13);
    assert!(apply(&mut rows, "p82", &event, no_read).unwrap().is_empty());
    event["previous"] = json!("p82");
    event["cursor"] = json!("p83");
    assert!(apply(&mut rows, "p82", &event, no_read).unwrap().is_empty());
    assert_eq!(text(&rows[&msg]), Some("😺e\u{301}"));
}

#[test]
fn append_is_limited_to_partial_text_and_the_wire_byte_bound() {
    let mut event = fixture("fixtures/22-append.json")["frames"][1]["params"].take();
    let msg = key("message", "rich13");
    let mut thinking = sample();
    thinking["item"]["kind"] = json!("thinking");
    let assistant = thinking["item"]
        .as_object_mut()
        .unwrap()
        .remove("assistant")
        .unwrap();
    thinking["item"]["thinking"] = assistant;
    let mut rows = seed(thinking.clone());
    assert_eq!(apply(&mut rows, "p81", &event, no_read).unwrap().len(), 1);
    assert_eq!(text(&rows[&msg]), Some("Δa"));

    thinking["item"]["thinking"]["partial"] = json!(false);
    let mut rows = seed(thinking);
    assert_eq!(apply(&mut rows, "p81", &event, |_, _| None), Err(()));

    let mut plain = sample();
    plain.as_object_mut().unwrap().remove("item");
    plain["body"] = json!("x".repeat(TEXT_LIMIT - 1));
    let mut rows = seed(plain);
    event["append"][0]["offset"] = json!(TEXT_LIMIT - 1);
    event["append"][0]["text"] = json!("Δ");
    let mut repaired = false;
    assert_eq!(
        apply(&mut rows, "p81", &event, |_, _| {
            repaired = true;
            None
        }),
        Err(())
    );
    assert!(repaired);
    event["append"][0]["text"] = json!("a");
    assert_eq!(apply(&mut rows, "p81", &event, no_read).unwrap().len(), 1);
    assert_eq!(text(&rows[&msg]).unwrap().len(), TEXT_LIMIT);
}

#[test]
fn a_point_read_ahead_of_the_stream_does_not_skip_other_keys() {
    let trace = fixture("fixtures/23-refresh.json");
    let event = &trace["frames"][0]["params"];
    let fresh = &trace["frames"][2]["result"]["items"][0];
    let mut rows = seed(sample());
    let mut calls = 0;
    let updates = apply(&mut rows, "p82", event, |conversation, message| {
        calls += 1;
        assert_eq!((conversation, message), ("c2", "rich13"));
        Some(fresh.clone())
    })
    .unwrap();
    assert_eq!(calls, 1);
    assert!(updates.is_empty());
    let follow = json!({
        "previous":"p83", "cursor":"p84", "remove":[],
        "put":[{"kind":"receipt", "id":"other", "rev":"1", "state":"applied"}],
        "append":[{"id":"rich13", "previousRev":"3", "rev":"4", "offset":5, "text":"extra"}]
    });
    assert!(apply(&mut rows, "p83", &follow, no_read)
        .unwrap()
        .is_empty());
    assert_eq!(&rows[&key("message", "rich13")], fresh);
    assert_eq!(rows[&key("receipt", "other")]["state"], "applied");
}

#[test]
fn broken_links_and_failed_repairs_cannot_publish_partial_changes() {
    let mut event = fixture("fixtures/23-refresh.json")["frames"][0]["params"].take();
    let msg = sample();
    let mut rows = seed(msg.clone());
    let draft = json!({"kind":"draft","id":"d","rev":"1","conversationId":"c2","text":"private"});
    rows.insert(key("draft", "d"), draft);
    let before = rows.clone();
    event["put"] = json!([{"kind":"receipt","id":"r","rev":"1","state":"accepted"}]);
    event["remove"] = json!([{"kind":"draft","id":"d","rev":"2"}]);
    assert_eq!(apply(&mut rows, "wrong", &event, no_read), Err(()));
    assert_eq!(apply(&mut Rows::new(), "p82", &event, no_read), Err(()));
    assert_eq!(apply(&mut rows, "p82", &event, |_, _| None), Err(()));
    for (field, bad) in [("id", "another"), ("conversationId", "c1"), ("author", "")] {
        let mut repair = msg.clone();
        repair["rev"] = json!("3");
        repair[field] = json!(bad);
        assert_eq!(
            apply(&mut rows, "p82", &event, |_, _| Some(repair.clone())),
            Err(())
        );
    }
    let delta = event["append"][0].clone();
    event["append"] = json!([delta, delta]);
    assert_eq!(apply(&mut rows, "p82", &event, no_read), Err(()));
    event["append"] = json!([delta]);
    event["put"] = json!([msg]);
    assert_eq!(apply(&mut rows, "p82", &event, no_read), Err(()));
    assert_eq!(rows, before);
}

#[test]
fn missing_keys_are_distinct_and_damaged_rows_replace_the_previous_value() {
    let mut rows = seed(sample());
    let event = json!({
        "previous":"p1", "cursor":"p2", "remove":[],
        "put":[null, {"id":"rich13"}, {"kind":"message", "id":"rich13", "rev":"2"}]
    });
    apply(&mut rows, "p1", &event, no_read).unwrap();
    assert_eq!(rows.len(), 3);
    let msg = key("message", "rich13");
    assert_eq!(rows[&msg], json!({"kind":"unreadable","key":msg}));
    for (k, row) in &rows {
        if k != &msg {
            assert!(k.kind.is_empty());
            assert_eq!(*row, json!({"kind":"unreadable","key":null}));
        }
    }
}

#[test]
fn history_uses_positive_i64_positions_and_keeps_open_work() {
    let original = fixture("fixtures/17-history.json")["frames"][1]["result"]["items"][0].take();
    let mut rows = Rows::new();
    for index in 0..105 {
        let mut row = original.clone();
        row["id"] = json!(index.to_string());
        row["position"] = json!((i64::MAX - 104 + index).to_string());
        if index == 1 {
            row["state"] = json!("queued");
        }
        if index == 2 {
            row["requestId"] = json!("r_abcdefghij");
        }
        rows.extend(seed(row));
    }
    let batch = fixture("fixtures/21-rich.json");
    for req in batch["frames"][1]["result"]["items"].as_array().unwrap() {
        if req["kind"] == "request" {
            rows.extend(seed(req.clone()));
        }
    }
    rows.extend(seed(json!({
        "kind":"message", "id":"other", "rev":"1", "conversationId":"elsewhere",
        "at":"2026-12-15T12:00:00Z", "position":"0001", "author":"user", "body":"x", "state":"complete"
    })));
    trim(&mut rows);
    for index in 0..105 {
        assert_eq!(
            rows.contains_key(&key("message", &index.to_string())),
            index >= 5 || index == 1 || index == 2
        );
    }
    assert!(rows.contains_key(&key("message", "other")));
    for bad in [
        "0",
        "9223372036854775808",
        "+1",
        "00000000000000000001",
        "3.5",
    ] {
        let mut row = original.clone();
        row["position"] = json!(bad);
        assert_eq!(decode(row).1["kind"], "unreadable");
    }
}

#[test]
fn run_order_compares_instants_then_start_then_opaque_id() {
    let batch = fixture("fixtures/30-projects.json");
    let mut rows = Rows::new();
    for row in batch["frames"][1]["result"]["items"].as_array().unwrap() {
        rows.extend(seed(row.clone()));
    }
    let mut row = rows[&key("run", "r1")].clone();
    row["generation"] = json!("previous");
    row["endedAt"] = json!("2026-12-16T13:00:01.100+01:00");
    for (id, start) in [("z", "00.120"), ("x", "00.121"), ("y", "00.121")] {
        row["id"] = json!(id);
        row["startedAt"] = json!(format!("2026-12-16T12:00:{start}Z"));
        rows.extend(seed(row.clone()));
    }
    trim(&mut rows);
    for id in ["y", "live", "r2", "r3"] {
        assert!(rows.contains_key(&key("run", id)));
    }
    for id in ["r1", "z", "x"] {
        assert!(!rows.contains_key(&key("run", id)));
    }
}

#[test]
fn a_repair_can_be_more_than_one_event_ahead() {
    let mut trace = fixture("fixtures/23-refresh.json");
    let mut newest = trace["frames"][2]["result"]["items"][0].take();
    newest["rev"] = json!("ahead");
    let mut rows = seed(sample());
    let next = json!({
        "previous":"p83", "cursor":"p84", "remove":[],
        "put":[{"kind":"receipt","id":"other","rev":"1","state":"applied"}],
        "append":[{"id":"rich13","previousRev":"3","rev":"4","offset":5,"text":"d"}]
    });
    for event in [&trace["frames"][0]["params"], &next] {
        let cursor = event["previous"].as_str().unwrap();
        let mut reads = 0;
        let updates = apply(&mut rows, cursor, event, |_, _| {
            reads += 1;
            Some(newest.clone())
        })
        .unwrap();
        assert_eq!(reads, 1);
        assert!(updates.is_empty());
        assert_eq!(rows[&key("message", "rich13")], newest);
    }
    assert_eq!(rows[&key("receipt", "other")]["state"], "applied");
}

#[test]
fn a_project_mark_is_kept_and_an_unknown_one_is_no_damage() {
    let page = fixture("fixtures/30-projects.json")["frames"][1]["result"]["items"].take();
    let conversation = page[0].clone();
    assert_eq!(
        conversation["projectMark"],
        json!({"mark":"atlas","tint":"atlas"})
    );
    for mark in [
        conversation["projectMark"].clone(),
        json!({"mark":"comet","tint":"atlas"}),
        json!("atlas"),
    ] {
        let mut row = conversation.clone();
        row["projectMark"] = mark.clone();
        let (id, row) = decode(row);
        assert_eq!(id, Some(key("conversation", "c1")));
        assert_eq!(row["kind"], "conversation");
        assert_eq!(row["projectMark"], mark);
    }
    let mut without = conversation;
    without.as_object_mut().unwrap().remove("projectMark");
    assert_eq!(decode(without).1["kind"], "conversation");
}

#[test]
fn choice_detail_keeps_the_scope_and_rejects_malformed_values() {
    let mut row = json!({
        "kind":"request","id":"q","rev":"1","conversationId":"c","generation":"g",
        "runId":"u","state":"open","responseMode":"live","question":"Run it?",
        "action":{"kind":"command","target":"atlas","command":"make test"},
        "choices":[{"id":"always","label":"Always allow","role":"other",
            "detail":"All commands in this project"}]
    });
    assert_eq!(decode(row.clone()).1, row);
    for invalid in [json!(""), json!(null), json!(42)] {
        row["choices"][0]["detail"] = invalid;
        assert_eq!(decode(row.clone()).1["kind"], "unreadable");
    }
}
