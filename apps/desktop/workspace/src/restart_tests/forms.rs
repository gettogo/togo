use super::*;
use crate::{answers::Ask, fixtures::fixture, records};

fn whole() -> Value {
    fixture("fixtures/forms/whole.json")["frames"].take()
}

fn open(ws: &Workspace, listener: &UnixListener, extras: &[Value]) -> (UnixStream, String) {
    let mut peer = accept_features(listener, "h1", "e1", json!(["forms.v1"]));
    let mut viewer = Window::subscribe(ws, "page");
    receive(&mut peer, 3, "workspace.read");
    let mut page = whole()[3]["result"].take();
    page["items"]
        .as_array_mut()
        .unwrap()
        .extend_from_slice(extras);
    reply(&mut peer, 3, page);
    follow(&mut peer, 4, "s1");
    history::wait_until_live(&mut viewer);
    (peer, viewer.stream)
}

fn ask(stream: &str, answers: Value) -> Ask {
    serde_json::from_value(json!({
        "stream":stream,"requestId":"q1","requestRev":"1","answers":answers
    }))
    .unwrap()
}

#[test]
fn one_whole_command_and_a_new_revision_while_the_writer_is_busy() {
    let (_home, listener, ws) = start();
    let frames = whole();
    let mut next = frames[3]["result"]["items"][2].clone();
    next["id"] = json!("next");
    let (mut peer, stream) = open(&ws, &listener, &[next.clone()]);
    let expected = &frames[6]["params"];
    let pending = ws
        .queue_answer("page", ask(&stream, expected["answers"].clone()), true)
        .unwrap();
    let p = receive(&mut peer, 5, "workspace.command");
    let mut command = expected.clone();
    command["commandId"] = p["commandId"].clone();
    assert_eq!(p, command);

    let mut second = ask(&stream, expected["answers"].clone());
    second.request_id = "next".into();
    let queued = ws.queue_answer("page", second, true).unwrap();
    next["rev"] = json!("2");
    next["form"]["questions"][1]["options"][1]["detail"] = json!("The target changed");
    peer.write_all(&event(
        json!({"previous":"s1","cursor":"s2","put":[next],"remove":[]}),
    ))
    .unwrap();
    let mut receipt = frames[7]["result"].clone();
    receipt["id"] = p["commandId"].clone();
    reply(&mut peer, 5, receipt.clone());
    assert_eq!(pending.wait()["receipt"], receipt);
    assert_eq!(queued.wait()["error"], "closed");
    drop(ws);
    no_more(&mut peer);
}

#[test]
fn missing_inactive_out_of_order_or_mixed_fields_never_reach_the_helper() {
    let (_home, listener, ws) = start();
    let (mut peer, stream) = open(&ws, &listener, &[]);
    let answers = whole()[6]["params"]["answers"].take();
    let fields = answers.as_array().unwrap();
    let first = &fields[0];
    let checks = &fields[1];
    let note = &fields[2];
    let local = json!({"questionId":"target","optionIds":["local"]});
    for invalid in [
        json!([]),
        json!([checks]),
        json!([first, checks]),
        json!([local, checks, note]),
        json!([local, checks, checks]),
        json!([checks, local]),
        json!([local, {"questionId":"checks[]","optionIds":["linux","mac"]}]),
        json!([local, {"questionId":"checks[]","optionIds":["mac","mac"]}]),
        json!([local, {"questionId":"checks[]","optionIds":["missing"]}]),
        json!([local, {"questionId":"checks[]","optionIds":[],"text":"ok"}]),
        json!([local, {"questionId":"checks[]","text":"é".repeat(2049)}]),
        json!([local, {"questionId":"checks[]","text":"\r"}]),
        json!([{"questionId":"target","text":"local"}, checks]),
        json!([{"questionId":"target","optionIds":["local","preview"]}, checks]),
    ] {
        assert_eq!(
            ws.queue_answer("page", ask(&stream, invalid), true)
                .err()
                .unwrap()["error"],
            "closed"
        );
    }
    let mut mixed = ask(&stream, answers);
    mixed.choice_id = Some("local".into());
    assert_eq!(
        ws.queue_answer("page", mixed, true).err().unwrap()["error"],
        "closed"
    );
    drop(ws);
    no_more(&mut peer);
}

#[test]
fn typed_answers_preserve_spaces_and_optional_fields_may_all_be_omitted() {
    let (_home, listener, ws) = start();
    let mut typed = whole()[3]["result"]["items"][2].take();
    typed["id"] = json!("typed");
    typed.as_object_mut().unwrap().remove("form");
    typed["choices"] =
        json!([{"id":"fixed","label":"Fixed"},{"id":"other","label":"Reply","acceptsText":true}]);
    let mut optional = whole()[3]["result"]["items"][2].take();
    optional["id"] = json!("optional");
    optional["form"]["questions"] = json!([optional["form"]["questions"][3]]);
    let (mut peer, stream) = open(&ws, &listener, &[typed, optional]);
    let typed = |choice: &str, text: &str| -> Ask {
        serde_json::from_value(json!({
            "stream":stream,"requestId":"typed","requestRev":"1","choiceId":choice,"text":text
        }))
        .unwrap()
    };
    for bad in [
        typed("other", ""),
        typed("fixed", "no"),
        typed("other", "a\u{0000}b"),
    ] {
        assert_eq!(
            ws.queue_answer("page", bad, true).err().unwrap()["error"],
            "closed"
        );
    }
    let text = "  Café\n\t ";
    let pending = ws.queue_answer("page", typed("other", text), true).unwrap();
    let command = receive(&mut peer, 5, "workspace.command");
    assert_eq!(command["text"], text);
    assert_eq!(command["choiceId"], "other");
    assert!(command.get("answers").is_none());
    reply(
        &mut peer,
        5,
        json!({"kind":"receipt","id":command["commandId"],"rev":"1","state":"accepted"}),
    );
    assert!(pending.wait().get("receipt").is_some());

    let mut empty = ask(&stream, json!([]));
    empty.request_id = "optional".into();
    let pending = ws.queue_answer("page", empty, true).unwrap();
    let command = receive(&mut peer, 6, "workspace.command");
    assert_eq!(command["answers"], json!([]));
    assert!(command.get("choiceId").is_none() && command.get("text").is_none());
    reply(
        &mut peer,
        6,
        json!({"kind":"receipt","id":command["commandId"],"rev":"1","state":"accepted"}),
    );
    assert!(pending.wait().get("receipt").is_some());
}

#[test]
fn the_same_cursor_in_another_projection_requires_a_new_snapshot() {
    let (_home, listener, ws) = start();
    let (peer, stream) = open(&ws, &listener, &[]);
    drop(peer);
    let mut legacy = accept(&listener, "h1", "e1");
    assert_eq!(
        receive(&mut legacy, 3, "workspace.read"),
        json!({"view":"snapshot"})
    );
    // The old projection must not expose even a well-formed form as live.
    reply(&mut legacy, 3, whole()[3]["result"].take());
    follow(&mut legacy, 4, "s1");
    let mut viewer = Window::subscribe(&ws, "legacy");
    history::wait_until_live(&mut viewer);
    let current = Window::subscribe(&ws, "check").until("copy");
    let entries = current["entries"].as_array().unwrap();
    assert!(entries
        .iter()
        .any(|row| row["kind"] == "unreadable" && row["key"]["id"] == "q1"));
    let answer = ask(&stream, whole()[6]["params"]["answers"].take());
    assert_eq!(
        ws.queue_answer("page", answer, true).err().unwrap()["error"],
        "stale"
    );
    drop(legacy);
    let mut full = accept_features(&listener, "h1", "e1", json!(["forms.v1"]));
    snapshot(&mut full, "s1", "2", "complete");
    drop(viewer);
    drop(ws);
    no_more(&mut full);
}

#[test]
fn a_private_field_keeps_the_whole_form_in_the_terminal() {
    let mut request = fixture("fixtures/forms/secret.json")["frames"][4]["params"]["put"][0].take();
    assert_eq!(records::decode(request.clone()).1, request);
    let mut live = request.clone();
    live["responseMode"] = json!("live");
    assert_eq!(records::decode(live).1["kind"], "unreadable");
    request["form"]["questions"][0]["default"] = json!(["local"]);
    assert_eq!(records::decode(request).1["kind"], "unreadable");
}
