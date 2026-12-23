use super::*;
use crate::{
    fixtures::fixture,
    reads::Query,
    records::{self, Key, Rows},
    wire::tests::Home,
};
use rusqlite::Connection;
use std::fs;

fn seeded(home: &Path) -> Cache {
    let mut cache = Cache::open(home, "installation").unwrap();
    cache.identify("host", "epoch", "desk").unwrap();
    let fixture = fixture("fixtures/07-snapshot.json");
    let mut rows = Rows::new();
    for index in [1, 3] {
        for row in fixture["frames"][index]["result"]["items"]
            .as_array()
            .unwrap()
        {
            let (key, entry) = records::decode(row.clone());
            assert_eq!(entry, *row);
            rows.insert(key.unwrap(), entry);
        }
    }
    cache.publish(rows, "s7".into(), Some(false)).unwrap();
    cache
}

pub(super) fn offline(cache: Cache) -> Workspace {
    let (jobs, _) = mpsc::sync_channel(1);
    Workspace {
        jobs,
        core: Arc::new(Mutex::new(Core {
            cache,
            answering: Default::default(),
            phase: "offline",
            windows: HashMap::new(),
            generation: 0,
            removed: Default::default(),
            change: None,
            pending: Changes::default(),
        })),
    }
}

fn take(work: &Workspace, label: &str, id: &str) -> Value {
    let event = work.next(label, id).expect("pending event");
    assert!(event.to_string().len() <= 2 << 20);
    let seq = event["seq"].as_u64().unwrap();
    assert!(work.next(label, id).is_none());
    assert_eq!(work.ack(label, id, seq)["ok"], true);
    event
}

#[test]
fn one_draft_wins_offline_and_a_clear_keeps_its_revision_after_reopen() {
    let home = Home::new();
    let work = offline(seeded(&home.0));
    let (one, _rx) = work.subscribe("one");
    let (two, _ry) = work.subscribe("two");
    assert_eq!(take(&work, "one", &one)["drafts"], json!([]));
    take(&work, "two", &two);
    let mut results = thread::scope(|scope| {
        let a = scope.spawn(|| work.draft("one", &one, "c2".into(), None, "👋".into(), None));
        let b = scope.spawn(|| work.draft("two", &two, "c2".into(), None, "café".into(), None));
        [a.join().unwrap(), b.join().unwrap()]
    });
    if results[0].get("saved").is_none() {
        results.swap(0, 1);
    }
    let saved = &results[0]["saved"];
    assert_eq!(results[1]["error"], "conflict");
    assert_eq!(results[1]["current"], *saved);
    work.lock().flush();
    for (label, id) in [("one", &one), ("two", &two)] {
        let batch = take(&work, label, id);
        assert_eq!(batch["drafts"], json!([saved]));
        assert_eq!(batch["cursor"], "s7");
    }
    let rev = saved["rev"].as_str().unwrap();
    assert_eq!(
        work.draft(
            "one",
            &one,
            "c2".into(),
            Some(rev.into()),
            "é".repeat(32769),
            None
        )["error"],
        "limit"
    );
    let cleared = work.draft(
        "one",
        &one,
        "c2".into(),
        Some(rev.into()),
        String::new(),
        None,
    );
    assert_ne!(cleared["saved"]["rev"], rev);
    drop(work);
    let cache = Cache::open(&home.0, "installation").unwrap();
    assert_eq!(cache.cursor, "s7");
    assert_eq!(json!(cache.drafts["c2"]), cleared["saved"]);
    // Saving locally cannot change the helper's shared draft.
    assert_eq!(
        cache.rows[&Key {
            kind: "draft".into(),
            id: "c2".into()
        }]["text"],
        "Retry Δ\n100%"
    );
}

#[test]
fn stream_identity_binds_all_reads_writes_and_acknowledgements() {
    let home = Home::new();
    let work = offline(seeded(&home.0));
    let (id, _rx) = work.subscribe("page");
    let query = || Query::Body {
        id: "m10".into(),
        rev: "1".into(),
    };
    assert_eq!(work.read("page", &id, query())["error"], "stale");
    work.next("page", &id).unwrap();
    assert_eq!(work.ack("foreign", &id, 1)["error"], "stale");
    assert_eq!(work.ack("page", &id, 2)["error"], "stale");
    assert_eq!(
        work.read("page", &id, query())["body"],
        "Check the retry limit."
    );
    assert_eq!(work.read("foreign", &id, query())["error"], "stale");
    let (replacement, _rx) = work.subscribe("page");
    work.disconnect("page", &id);
    assert_eq!(work.ack("page", &id, 1)["error"], "stale");
    assert_eq!(
        work.draft("page", &id, "c2".into(), None, "bad".into(), None)["error"],
        "stale"
    );
    assert_eq!(work.read("page", &id, query())["error"], "stale");
    assert_eq!(take(&work, "page", &replacement)["seq"], 1);
    let older = Query::Older {
        conversation: "c2".into(),
        before: "m10".into(),
        page: Some("invented".into()),
    };
    assert_eq!(work.read("page", &replacement, older)["error"], "stale");
}

#[test]
fn a_patch_read_needs_the_change_at_the_revision_this_stream_saw() {
    let home = Home::new();
    let mut cache = Cache::open(&home.0, "installation").unwrap();
    cache.identify("host", "epoch", "desk").unwrap();
    let change = json!({
        "kind":"change", "id":"d", "rev":"2", "conversationId":"c2", "runId":"u2",
        "base":"b", "head":"worktree", "path":"a.go", "patchRef":"digest"
    });
    let (key, entry) = records::decode(change.clone());
    assert_eq!(entry, change);
    let rows = Rows::from([(key.unwrap(), entry)]);
    cache.publish(rows, "s7".into(), Some(false)).unwrap();
    let work = offline(cache);
    let (id, _rx) = work.subscribe("page");
    let ask = |change: &str, rev: &str| Query::Patch {
        id: change.into(),
        rev: rev.into(),
    };
    assert_eq!(work.read("page", &id, ask("d", "2"))["error"], "stale");
    work.next("page", &id).unwrap();
    // Allowed now, and there is no helper to read it from.
    assert_eq!(work.read("page", &id, ask("d", "2"))["error"], "offline");
    assert_eq!(work.read("page", &id, ask("d", "1"))["error"], "stale");
    assert_eq!(work.read("page", &id, ask("x", "2"))["error"], "stale");
    assert_eq!(work.read("foreign", &id, ask("d", "2"))["error"], "stale");
    work.disconnect("page", &id);
    assert_eq!(work.read("page", &id, ask("d", "2"))["error"], "stale");
}

#[test]
fn a_slow_reader_resets_only_after_ack_and_gets_the_same_copy() {
    let home = Home::new();
    let work = offline(seeded(&home.0));
    let (fast, _rx) = work.subscribe("fast");
    let (slow, _ry) = work.subscribe("slow");
    take(&work, "fast", &fast);
    let held = work.next("slow", &slow).unwrap();
    let mut rev = None;
    for n in 0..34 {
        let result = work.draft("fast", &fast, "c2".into(), rev, n.to_string(), None);
        rev = Some(result["saved"]["rev"].as_str().unwrap().to_owned());
        work.lock().flush();
        let batch = take(&work, "fast", &fast);
        assert_eq!(batch["drafts"][0], result["saved"]);
        assert_eq!(batch["seq"], n + 2);
        assert!(work.next("slow", &slow).is_none());
    }
    assert_eq!(held["seq"], 1);
    assert_eq!(work.ack("slow", &slow, 1)["ok"], true);
    let reset = take(&work, "slow", &slow);
    assert_eq!(reset["type"], "reset");
    assert_eq!(reset["reason"], "lag");
    let (new_slow, _ry) = work.subscribe("slow");
    let (new_fast, _rx) = work.subscribe("fast");
    let mut a = take(&work, "slow", &new_slow);
    let mut b = take(&work, "fast", &new_fast);
    a["stream"] = Value::Null;
    b["stream"] = Value::Null;
    assert_eq!(a, b);
    assert_eq!(a["drafts"][0]["text"], "33");
}

#[test]
fn a_large_initial_copy_splits_only_between_entries() {
    let mut cache = Cache::default();
    for index in 0..100 {
        let key = Key {
            kind: "message".into(),
            id: index.to_string(),
        };
        cache.rows.insert(
            key.clone(),
            json!({"kind":"message","id":key.id,"conversationId":"c",
            "rev":"1","body":"👋".repeat(16000)}),
        );
    }
    cache.cursor = "1".into();
    let work = offline(cache);
    let (id, _rx) = work.subscribe("large");
    let mut ids = std::collections::HashSet::new();
    for part in 0..10 {
        let page = take(&work, "large", &id);
        assert_eq!(page["part"], part);
        for item in page["entries"].as_array().unwrap() {
            assert!(ids.insert(item["id"].clone()));
            assert_eq!(item["body"].as_str().unwrap().len(), 64000);
        }
        if page["last"] == true {
            break;
        }
    }
    assert_eq!(ids.len(), 100);
    assert!(work.next("large", &id).is_none());
}

#[test]
fn consecutive_suffixes_coalesce_but_a_replacement_breaks_the_chain() {
    let events = fixture("fixtures/22-append.json");
    for finish in [false, true] {
        let mut rows = Rows::new();
        let mut cursor = "p80".to_string();
        let mut changes = Changes::default();
        for i in 0..if finish { 4 } else { 3 } {
            let input = &events["frames"][i]["params"];
            let before = rows.clone();
            let grow = records::apply(&mut rows, &cursor, input, |_, _| None).unwrap();
            cursor = input["cursor"].as_str().unwrap().into();
            if i != 0 {
                changes.update(&before, &rows, grow);
            }
        }
        let (mut window, _rx) = Stream::new();
        window.push(changes.finish(&cursor).unwrap());
        let batch = window.next().unwrap();
        if finish {
            assert_eq!(batch["grow"], json!([]));
            assert_eq!(batch["entries"][0]["rev"], "4");
        } else {
            assert_eq!(batch["entries"], json!([]));
            assert_eq!(
                batch["grow"],
                json!([{"key":{"kind":"message","id":"rich13"},
                "rev":"3","from":1,"text":"abc"}])
            );
        }
    }
}

#[test]
fn damaged_rows_rebuild_without_releasing_the_pin_or_discarding_drafts() {
    let home = Home::new();
    let mut cache = seeded(&home.0);
    cache.save("c2".into(), None, "keep".into(), None).unwrap();
    drop(cache);
    let path = home.0.join("preview-cache/copy.sqlite");
    Connection::open(&path)
        .unwrap()
        .execute("UPDATE entries SET payload='?' WHERE id='m10'", [])
        .unwrap();
    assert!(Cache::open(&home.0, "wrong").is_err());
    let mut cache = Cache::open(&home.0, "installation").unwrap();
    assert_eq!(cache.host, "host");
    assert!(cache.cursor.is_empty() && cache.rows.is_empty());
    assert_eq!(cache.drafts["c2"].text, "keep");
    assert!(cache.identify("other", "epoch", "desk").is_err());
    cache.identify("host", "next", "desk").unwrap();
    drop(cache);
    let cache = Cache::open(&home.0, "installation").unwrap();
    assert!(cache.drafts.is_empty() && cache.rows.is_empty() && cache.cursor.is_empty());
    drop(cache);
    Connection::open(&path)
        .unwrap()
        .execute("DELETE FROM pin", [])
        .unwrap();
    assert!(Cache::open(&home.0, "installation").is_err());
}

#[test]
fn a_substituted_cache_never_opens() {
    let home = Home::new();
    let path = home.0.join("preview-cache");
    std::os::unix::fs::symlink(home.0.join("run"), &path).unwrap();
    assert!(Cache::open(&home.0, "installation").is_err());
    assert_eq!(fs::read_dir(home.0.join("run")).unwrap().count(), 0);
}

#[test]
fn revocation_survives_a_purge_that_could_not_commit() {
    let home = Home::new();
    let mut cache = seeded(&home.0);
    cache
        .save("c2".into(), None, "private".into(), None)
        .unwrap();
    drop(cache);
    let dir = home.0.join("preview-cache");
    let path = dir.join("copy.sqlite");
    Connection::open(&path).unwrap().execute_batch(
        "CREATE TRIGGER stop_purge BEFORE DELETE ON entries BEGIN SELECT RAISE(ABORT,'test'); END;"
    ).unwrap();
    let mut cache = Cache::open(&home.0, "installation").unwrap();
    assert!(cache.purge().is_err());
    assert!(cache.rows.is_empty() && cache.drafts.is_empty());
    drop(cache);
    assert!(!dir.join("restore").exists());
    assert!(Cache::open(&home.0, "installation").is_err());
    Connection::open(&path)
        .unwrap()
        .execute_batch("DROP TRIGGER stop_purge")
        .unwrap();
    let cache = Cache::open(&home.0, "installation").unwrap();
    assert_eq!(cache.host, "host");
    assert!(cache.cursor.is_empty() && cache.rows.is_empty() && cache.drafts.is_empty());
}

#[test]
fn returning_to_the_original_host_cancels_an_undelivered_mismatch() {
    let (mut stream, _rx) = Stream::new();
    stream.connection(json!({"phase":"offline"}));
    stream.next().unwrap();
    stream.mismatch(json!({"type":"helperChange","newHostId":"other"}));
    stream.connection(json!({"phase":"following"}));
    assert!(stream.ack(1));
    assert_eq!(stream.next().unwrap()["state"]["phase"], "following");
    assert!(stream.ack(2));
    assert!(stream.next().is_none());
}

#[test]
fn a_stale_editor_without_a_stored_draft_can_retry_from_the_conflict() {
    let home = Home::new();
    let work = offline(seeded(&home.0));
    let (id, _rx) = work.subscribe("editor");
    take(&work, "editor", &id);
    let first = work.draft(
        "editor",
        &id,
        "c2".into(),
        Some("old".into()),
        "edit".into(),
        None,
    );
    assert_eq!(first["error"], "conflict");
    assert_eq!(first["current"]["text"], "");
    let rev = first["current"]["rev"].as_str().unwrap();
    assert!(!rev.is_empty());
    work.lock().flush();
    assert_eq!(take(&work, "editor", &id)["drafts"][0], first["current"]);
    let second = work.draft(
        "editor",
        &id,
        "c2".into(),
        Some(rev.into()),
        "edit".into(),
        None,
    );
    assert_eq!(second["saved"]["text"], "edit");
}

#[test]
fn after_helper_change_only_a_reset_can_reach_that_stream() {
    let (mut stream, _rx) = Stream::new();
    stream.mismatch(json!({"type":"helperChange"}));
    assert_eq!(stream.next().unwrap()["type"], "helperChange");
    assert!(stream.ack(1));
    stream.connection(json!({"phase":"offline"}));
    stream.mismatch(json!({"type":"helperChange"}));
    assert!(stream.next().is_none());
    stream.connection(json!({"phase":"following"}));
    assert_eq!(stream.next().unwrap()["type"], "reset");
}

#[test]
fn an_unresolved_conflict_returns_in_the_next_copy_until_one_revision_wins() {
    for mine in ["other draft", ""] {
        let home = Home::new();
        let work = offline(seeded(&home.0));
        let (id, _rx) = work.subscribe("one");
        take(&work, "one", &id);
        let save =
            |base, text: &str, aside| work.draft("one", &id, "c2".into(), base, text.into(), aside);
        let primary = save(None, "saved", None);
        assert!(primary["saved"].get("aside").is_none());
        let base = Some(primary["saved"]["rev"].as_str().unwrap().to_owned());
        assert_eq!(
            save(base.clone(), "saved", Some("é".repeat(32769)))["error"],
            "limit"
        );
        assert_eq!(
            save(base.clone(), "changed", Some(mine.into()))["current"],
            primary["saved"]
        );
        let pair = save(base.clone(), "saved", Some(mine.into()))["saved"].clone();
        assert_eq!(pair["aside"], mine);
        assert_eq!(pair["text"], "saved");
        assert_ne!(pair["rev"], primary["saved"]["rev"]);
        assert_eq!(save(base, "late", None)["current"], pair);
        let revision = Some(pair["rev"].as_str().unwrap().to_owned());
        work.lock().flush();
        assert_eq!(take(&work, "one", &id)["drafts"][0], pair);
        drop(work);

        let work = offline(Cache::open(&home.0, "installation").unwrap());
        let (id, _rx) = work.subscribe("two");
        assert_eq!(take(&work, "two", &id)["drafts"][0], pair);
        let winner = work.draft("two", &id, "c2".into(), revision, mine.into(), None);
        assert_eq!(winner["saved"]["text"], mine);
        assert!(winner["saved"].get("aside").is_none());
        drop(work);
        let cache = Cache::open(&home.0, "installation").unwrap();
        assert_eq!(json!(cache.drafts["c2"]), winner["saved"]);
    }
}

#[test]
fn two_windows_editing_the_aside_cannot_overwrite_an_unseen_revision() {
    let home = Home::new();
    let work = offline(seeded(&home.0));
    let (one, _rx) = work.subscribe("one");
    take(&work, "one", &one);
    let primary = work.draft("one", &one, "c2".into(), None, "saved".into(), None);
    let edit = |name, id: &str, pair: &Value, text: &str| {
        let rev = pair["rev"].as_str().unwrap().to_owned();
        work.draft(
            name,
            id,
            "c2".into(),
            Some(rev),
            "saved".into(),
            Some(text.to_owned()),
        )
    };
    let first = edit("one", &one, &primary["saved"], "min");
    work.lock().flush();
    let (two, _ry) = work.subscribe("two");
    let seen = take(&work, "two", &two)["drafts"][0].clone();
    assert_eq!(seen, first["saved"]);
    let last = edit("one", &one, &seen, "mine");
    let saved = &last["saved"];
    assert_eq!(saved["aside"], "mine");
    assert_ne!(saved["rev"], seen["rev"]);
    let late = edit("two", &two, &seen, "minor");
    assert_eq!(late["error"], "conflict");
    assert_eq!(late["current"], *saved);
    drop(work);
    let reopened = offline(Cache::open(&home.0, "installation").unwrap());
    let (id, _rx) = reopened.subscribe("next");
    let next = take(&reopened, "next", &id);
    assert_eq!(next["drafts"][0]["text"], "saved");
    assert_eq!(next["drafts"][0]["aside"], "mine");
}
