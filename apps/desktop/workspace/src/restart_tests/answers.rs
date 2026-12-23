use super::*;
use crate::answers::Ask;

fn request() -> Value {
    json!({
        "kind":"request", "id":"q", "rev":"r3", "conversationId":"c",
        "generation":"g", "runId":"u", "state":"open", "responseMode":"live",
        "question":"Proceed?", "action":{"kind":"permission","target":"example"},
        "choices":[{"id":"once","label":"Once"},{"id":"other","label":"Other","acceptsText":true}]
    })
}

fn ask(stream: &str) -> Ask {
    serde_json::from_value(json!({
        "stream":stream,"requestId":"q","requestRev":"r3","choiceId":"once"
    }))
    .unwrap()
}

fn ready(ws: &Workspace, listener: &UnixListener) -> (UnixStream, String) {
    let mut peer = accept(listener, "h", "e");
    let mut viewer = Window::subscribe(ws, "page");
    receive(&mut peer, 3, "workspace.read");
    let mut conversation = chat();
    conversation["actions"] = json!(["answer"]);
    let mut next = request();
    next["id"] = json!("next");
    reply(
        &mut peer,
        3,
        json!({"cursor":"s","items":[conversation,request(),next]}),
    );
    follow(&mut peer, 4, "s");
    history::wait_until_live(&mut viewer);
    (peer, viewer.stream)
}

#[test]
fn the_page_cannot_supply_the_target_or_a_command_id() {
    for field in [
        "commandId",
        "op",
        "conversationId",
        "generation",
        "runId",
        "answers",
    ] {
        let mut raw = json!({"stream":"s","requestId":"q","requestRev":"r3","choiceId":"once"});
        raw[field] = json!("extra");
        assert!(serde_json::from_value::<Ask>(raw).is_err(), "{field}");
    }
}

#[test]
fn refusals_leave_the_wire_untouched() {
    let (_home, listener, ws) = start();
    let (mut peer, stream) = ready(&ws, &listener);
    let refused = |ask, focus, why: &str| {
        let Err(result) = ws.queue_answer("page", ask, focus) else {
            panic!("unexpected answer, wanted {why}");
        };
        assert_eq!(result["error"], why);
    };
    refused(ask("previous"), true, "stale");
    refused(ask(&stream), false, "inactive");
    let mut old = ask(&stream);
    old.request_rev = "r2".into();
    refused(old, true, "closed");
    for choice in ["other", "missing"] {
        let mut bad = ask(&stream);
        bad.choice_id = Some(choice.into());
        refused(bad, true, "closed");
    }
    let mut absent = ask(&stream);
    absent.request_id = "absent".into();
    refused(absent, true, "closed");
    for (kind, id, field, value) in [
        ("request", "q", "state", json!("claimed")),
        ("request", "q", "responseMode", json!("terminal")),
        ("request", "q", "form", json!({})),
        ("conversation", "c", "actions", json!(["send"])),
        ("conversation", "c", "generation", json!("new")),
    ] {
        let key = crate::records::Key {
            kind: kind.into(),
            id: id.into(),
        };
        let mut row = ws.lock().cache.rows[&key].clone();
        let original = row.clone();
        row[field] = value;
        ws.lock().cache.rows.insert(key.clone(), row);
        refused(ask(&stream), true, "closed");
        ws.lock().cache.rows.insert(key, original);
    }
    ws.lock().phase("offline");
    refused(ask(&stream), true, "offline");
    drop(ws);
    no_more(&mut peer);
}

#[test]
fn one_in_flight_across_windows_and_a_fresh_command_per_call() {
    let (_home, listener, ws) = start();
    let (mut peer, stream) = ready(&ws, &listener);
    let mut second = Window::subscribe(&ws, "other");
    history::wait_until_live(&mut second);
    let mut previous = String::new();
    for id in 5..=6 {
        let pending = ws.queue_answer("page", ask(&stream), true).unwrap();
        let p = receive(&mut peer, id, "workspace.command");
        let command = p["commandId"].as_str().unwrap();
        assert!(!command.is_empty() && command != previous);
        previous = command.into();
        assert_eq!(
            p,
            json!({"op":"answer","commandId":command,"conversationId":"c",
            "generation":"g","runId":"u","requestId":"q","requestRev":"r3","choiceId":"once"})
        );
        let other = ws
            .queue_answer("other", ask(&second.stream), true)
            .err()
            .unwrap();
        assert_eq!(other["error"], "busy");
        let receipt = json!({"kind":"receipt","id":command,"rev":"1","requestId":"q",
            "state":"refused","reason":"already_claimed"});
        reply(&mut peer, id, receipt.clone());
        assert_eq!(pending.wait(), json!({"stream":stream,"receipt":receipt}));
    }
    drop(second);
    drop(ws);
    no_more(&mut peer);
}

#[test]
fn apply_the_request_update_before_returning_the_receipt() {
    let (_home, listener, ws) = start();
    let (mut peer, stream) = ready(&ws, &listener);
    let pending = ws.queue_answer("page", ask(&stream), true).unwrap();
    let p = receive(&mut peer, 5, "workspace.command");
    // The reader is waiting for the first reply. A different request
    // can close while its answer is waiting for a turn on the socket.
    let mut next = ask(&stream);
    next.request_id = "next".into();
    let queued = ws.queue_answer("page", next, true).unwrap();
    let mut claimed = request();
    claimed["state"] = json!("claimed");
    claimed["rev"] = json!("r4");
    let mut other = claimed.clone();
    other["id"] = json!("next");
    peer.write_all(&event(
        json!({"previous":"s","cursor":"s2","put":[claimed,other],"remove":[]}),
    ))
    .unwrap();
    let receipt =
        json!({"kind":"receipt","id":p["commandId"],"rev":"1","state":"accepted","requestId":"q"});
    reply(&mut peer, 5, receipt.clone());
    assert_eq!(pending.wait()["receipt"], receipt);
    assert_eq!(queued.wait()["error"], "closed");
    assert_eq!(
        ws.queue_answer("page", ask(&stream), true).err().unwrap()["error"],
        "closed"
    );
    drop(ws);
    no_more(&mut peer);
}

#[test]
fn no_retry_when_the_answer_may_have_arrived() {
    let (_home, listener, ws) = start();
    let (mut peer, stream) = ready(&ws, &listener);
    let pending = ws.queue_answer("page", ask(&stream), true).unwrap();
    receive(&mut peer, 5, "workspace.command");
    let mut next = ask(&stream);
    next.request_id = "next".into();
    let queued = ws.queue_answer("page", next, true).unwrap();
    drop(peer);
    assert_eq!(pending.wait(), json!({"stream":stream,"error":"unknown"}));
    let mut peer = accept(&listener, "h", "e");
    follow(&mut peer, 3, "s");
    assert_eq!(queued.wait()["error"], "offline");
    let mut viewer = Window::subscribe(&ws, "again");
    history::wait_until_live(&mut viewer);
    drop(viewer);
    drop(ws);
    no_more(&mut peer);
}

#[test]
fn unsupported_and_untrustworthy_replies_are_distinct() {
    for code in [-32601, -32005, 0, 1] {
        let (_home, listener, ws) = start();
        let (mut peer, stream) = ready(&ws, &listener);
        let pending = ws.queue_answer("page", ask(&stream), true).unwrap();
        let p = receive(&mut peer, 5, "workspace.command");
        if code < 0 {
            let err = json!({"jsonrpc":"2.0","id":5,"error":{"code":code,"message":"unsupported"}});
            peer.write_all(&frame(err)).unwrap();
            assert_eq!(pending.wait()["error"], "unsupported");
        } else {
            let mut bad = json!({"kind":"receipt","id":"other","rev":"1","state":"accepted"});
            if code == 1 {
                bad["id"] = p["commandId"].clone();
                bad["state"] = json!("invalid");
            }
            reply(&mut peer, 5, bad);
            assert_eq!(pending.wait()["error"], "unknown");
        }
    }
}
