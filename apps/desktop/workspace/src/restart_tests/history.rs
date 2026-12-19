use super::*;
use crate::reads::Query;

fn read(ws: &Workspace, stream: &str, query: Query) -> thread::JoinHandle<Value> {
    let client = ws.clone();
    let id = stream.to_string();
    thread::spawn(move || client.read("page", &id, query))
}

fn older(page: Option<&str>) -> Query {
    Query::Older {
        conversation: "c".into(),
        before: "m2".into(),
        page: page.map(String::from),
    }
}

fn historical(index: usize, rev: &str) -> Value {
    let mut row = message(rev, "past");
    row["id"] = json!(format!("m{index}"));
    row["state"] = json!("complete");
    row["position"] = json!(index.to_string());
    row
}

pub(super) fn wait_until_live(viewer: &mut Window<'_>) {
    let copy = viewer.until("copy");
    if copy["state"]["phase"] != "following" {
        assert_eq!(viewer.until("connection")["state"]["phase"], "following");
    }
}

#[test]
fn live_replacements_and_deletions_win_even_beyond_the_recent_window() {
    let (_home, listener, ws) = start();
    let mut peer = accept(&listener, "host", "epoch");
    receive(&mut peer, 3, "workspace.read");
    let mut rows = vec![chat()];
    rows.extend((2..=101).map(|n| historical(n, "1")));
    reply(&mut peer, 3, json!({"cursor":"s1","items":rows}));
    follow(&mut peer, 4, "s1");
    let mut viewer = Window::subscribe(&ws, "page");
    wait_until_live(&mut viewer);
    let page = read(&ws, &viewer.stream, older(None));
    assert_eq!(
        receive(&mut peer, 5, "workspace.read"),
        json!({
            "view":"messages","conversationId":"c","messageId":"m2","direction":"before"
        })
    );
    reply(
        &mut peer,
        5,
        json!({"cursor":"s1","items":[historical(1,"1")],"next":"more"}),
    );
    assert_eq!(page.join().unwrap()["next"], "more");
    let followup = read(&ws, &viewer.stream, older(Some("more")));
    assert_eq!(receive(&mut peer, 6, "workspace.read")["page"], "more");
    reply(&mut peer, 6, json!({"cursor":"s1","items":[]}));
    assert_eq!(followup.join().unwrap()["items"], json!([]));
    assert_eq!(
        ws.read("page", &viewer.stream, older(Some("more")))["error"],
        "stale"
    );

    peer.write_all(&event(
        json!({"previous":"s1","cursor":"s2","put":[historical(1,"2")],"remove":[]}),
    ))
    .unwrap();
    assert_eq!(
        viewer.until("batch")["entries"],
        json!([historical(1, "2")])
    );
    peer.write_all(&event(json!({"previous":"s2","cursor":"s3","put":[],
        "remove":[{"kind":"message","id":"m1","rev":"3"}]})))
        .unwrap();
    assert_eq!(
        viewer.until("batch")["remove"],
        json!([{"kind":"message","id":"m1"}])
    );
    let body = Query::Body {
        id: "m1".into(),
        rev: "2".into(),
    };
    assert_eq!(ws.read("page", &viewer.stream, body)["error"], "stale");
    drop(ws);
    no_more(&mut peer);
}

#[test]
fn large_body_is_pinned_and_does_not_reset_a_second_reader_on_overflow() {
    let (_home, listener, ws) = start();
    let mut peer = accept(&listener, "host", "epoch");
    receive(&mut peer, 3, "workspace.read");
    let mut row = message("1", "");
    row.as_object_mut().unwrap().remove("body");
    row["bodyRef"] = json!("b");
    row["state"] = json!("complete");
    reply(&mut peer, 3, json!({"cursor":"s1","items":[chat(),row]}));
    follow(&mut peer, 4, "s1");
    let mut viewer = Window::subscribe(&ws, "page");
    wait_until_live(&mut viewer);
    let mut watcher = Window::subscribe(&ws, "second");
    wait_until_live(&mut watcher);
    let query = || Query::Body {
        id: "m".into(),
        rev: "1".into(),
    };
    let body = read(&ws, &viewer.stream, query());
    let chunk = "x".repeat(1_000_000);
    for n in 0..17 {
        let params = receive(&mut peer, 5 + n, "workspace.read");
        assert_eq!(params["messageRev"], "1");
        assert_eq!(params["messageId"], "m");
        if n > 0 {
            assert_eq!(params["page"], n.to_string());
        }
        reply(
            &mut peer,
            5 + n,
            json!({"cursor":"s1","items":[{"kind":"body","text":chunk}],"next":(n+1).to_string()}),
        );
    }
    assert_eq!(body.join().unwrap()["error"], "limit");
    peer.write_all(&event(
        json!({"previous":"s1","cursor":"s2","put":[],"remove":[]}),
    ))
    .unwrap();
    assert_eq!(watcher.until("batch")["cursor"], "s2");
    let body = read(&ws, &viewer.stream, query());
    receive(&mut peer, 22, "workspace.read");
    reply(
        &mut peer,
        22,
        json!({"cursor":"s2","items":[{"kind":"body","text":"Δ"}],"next":"b"}),
    );
    assert_eq!(receive(&mut peer, 23, "workspace.read")["page"], "b");
    reply(
        &mut peer,
        23,
        json!({"cursor":"s2","items":[{"kind":"body","text":"👋"}]}),
    );
    assert_eq!(body.join().unwrap()["body"], "Δ👋");
    drop(ws);
    no_more(&mut peer);
}

#[test]
fn a_history_page_racing_a_deletion_cannot_revive_the_deleted_message() {
    let (_home, listener, ws) = start();
    let mut peer = accept(&listener, "host", "epoch");
    receive(&mut peer, 3, "workspace.read");
    reply(
        &mut peer,
        3,
        json!({"cursor":"s1","items":[chat(),historical(2,"1")]}),
    );
    follow(&mut peer, 4, "s1");
    let mut viewer = Window::subscribe(&ws, "page");
    wait_until_live(&mut viewer);
    let read_page = read(&ws, &viewer.stream, older(None));
    receive(&mut peer, 5, "workspace.read");
    peer.write_all(&event(json!({"previous":"s1","cursor":"s2","put":[],
        "remove":[{"kind":"message","id":"m1","rev":"2"}]})))
        .unwrap();
    reply(
        &mut peer,
        5,
        json!({"cursor":"s1","items":[historical(1,"1")]}),
    );
    assert_eq!(read_page.join().unwrap()["items"], json!([]));
    assert_eq!(viewer.until("batch")["remove"][0]["id"], "m1");
    drop(ws);
    no_more(&mut peer);
}

#[test]
fn trimming_the_copy_never_deletes_a_readers_history_or_run_markers() {
    use std::collections::BTreeMap;
    let (_home, listener, ws) = start();
    let mut peer = accept(&listener, "host", "epoch");
    receive(&mut peer, 3, "workspace.read");
    let run = |n: usize| {
        json!({"kind":"run","id":format!("run{n}"),"rev":"1","conversationId":"c",
        "generation":"g","phase":"completed","startedAt":"2026-12-16T11:00:00Z",
        "endedAt":format!("2026-12-16T12:0{n}:00Z")})
    };
    let mut rows = vec![chat(), run(1)];
    rows.extend((2..=101).map(|n| historical(n, "1")));
    reply(&mut peer, 3, json!({"cursor":"s1","items":rows}));
    follow(&mut peer, 4, "s1");
    let mut viewer = Window::subscribe(&ws, "page");
    let copy = viewer.until("copy");
    if copy["state"]["phase"] != "following" {
        viewer.until("connection");
    }
    let mut visible = BTreeMap::new();
    let page = read(&ws, &viewer.stream, older(None));
    receive(&mut peer, 5, "workspace.read");
    reply(
        &mut peer,
        5,
        json!({"cursor":"s1","items":[historical(1,"1")]}),
    );
    let history = page.join().unwrap();
    for item in copy["entries"]
        .as_array()
        .unwrap()
        .iter()
        .chain(history["items"].as_array().unwrap())
    {
        visible.insert(item["id"].as_str().unwrap().to_owned(), item.clone());
    }
    peer.write_all(&event(json!({"previous":"s1","cursor":"s2",
        "put":[historical(102,"1"),run(2)],"remove":[]})))
        .unwrap();
    let batch = viewer.until("batch");
    assert_eq!(batch["remove"], json!([]));
    for item in batch["entries"].as_array().unwrap() {
        visible.insert(item["id"].as_str().unwrap().to_owned(), item.clone());
    }
    for n in 1..=102 {
        assert_eq!(visible[&format!("m{n}")], historical(n, "1"));
    }
    assert_eq!(visible["run1"], run(1));
    assert_eq!(visible["run2"], run(2));
    let latest = Window::subscribe(&ws, "second").until("copy");
    let entries = latest["entries"].as_array().unwrap();
    assert_eq!(
        entries
            .iter()
            .filter(|row| row["kind"] == "message")
            .count(),
        100
    );
    assert!(!entries
        .iter()
        .any(|row| row["id"] == "run1" || row["id"] == "m2"));
    peer.write_all(&event(json!({"previous":"s2","cursor":"s3","put":[],
        "remove":[{"kind":"message","id":"m2","rev":"2"}]})))
        .unwrap();
    assert_eq!(
        viewer.until("batch")["remove"],
        json!([{"kind":"message","id":"m2"}])
    );
}
