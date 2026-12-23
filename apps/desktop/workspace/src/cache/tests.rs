use super::*;
use crate::{fixtures::fixture, wire::tests::Home};

fn open(home: &Home) -> Cache {
    Cache::open(&home.0, "installation").unwrap()
}

fn draft(cache: &mut Cache, text: &str) -> Local {
    let mut rows = Rows::new();
    let page = fixture("fixtures/07-snapshot.json");
    for i in [1, 3] {
        for row in page["frames"][i]["result"]["items"].as_array().unwrap() {
            let (key, entry) = records::decode(row.clone());
            rows.insert(key.unwrap(), entry);
        }
    }
    cache.publish(rows, "s7".into(), Some(false)).unwrap();
    cache.save("c2".into(), None, text.into(), None).unwrap()
}

fn archived(cache: &Cache) -> Vec<(String, Local)> {
    let db = cache.db.as_ref().unwrap();
    let mut stmt = db
        .prepare("SELECT epoch,id,rev,body,aside FROM archived_local ORDER BY epoch,id,rev")
        .unwrap();
    let rows = stmt
        .query_map([], |r| {
            Ok((
                r.get(0)?,
                Local {
                    conversation_id: r.get(1)?,
                    rev: r.get(2)?,
                    text: r.get(3)?,
                    aside: r.get(4)?,
                },
            ))
        })
        .unwrap();
    rows.collect::<Result<_, _>>().unwrap()
}

fn assert_empty(cache: &Cache) {
    assert!(cache.cursor.is_empty() && cache.verified.is_none());
    assert!(cache.rows.is_empty() && cache.drafts.is_empty());
}

#[test]
fn upgrading_an_existing_copy_preserves_drafts_under_their_original_epochs() {
    let home = Home::new();
    let mut cache = open(&home);
    cache.identify("host", "e1", "desk").unwrap();
    let first = draft(&mut cache, "café\n👋");
    // Simulate an installation with the original live-drafts-only schema.
    cache
        .writer()
        .unwrap()
        .execute_batch("DROP TABLE IF EXISTS archived_local; ALTER TABLE local DROP COLUMN aside; ALTER TABLE version DROP COLUMN forms")
        .unwrap();
    drop(cache);

    let mut cache = open(&home);
    assert!(!cache.forms);
    assert_eq!(cache.drafts["c2"], first);
    cache.identify("host", "e2", "desk").unwrap();
    assert_empty(&cache);
    let second = draft(&mut cache, "the same conversation ID on a new epoch");
    cache.identify("host", "e3", "desk").unwrap();
    drop(cache);

    let mut cache = open(&home);
    assert_eq!(cache.epoch, "e3");
    assert_empty(&cache);
    let saved = vec![("e1".to_owned(), first), ("e2".to_owned(), second)];
    assert_eq!(archived(&cache), saved);
    let current = draft(&mut cache, "current");
    cache.identify("host", "e3", "renamed").unwrap();
    assert_eq!(cache.drafts["c2"], current);
    assert_eq!(archived(&cache), saved);
}

#[test]
fn failed_epoch_switch_preserves_the_live_copy_and_draft_on_disk_and_in_memory() {
    let home = Home::new();
    let mut cache = open(&home);
    cache.identify("host", "e1", "desk").unwrap();
    let first = draft(&mut cache, "still live");
    let snapshot = cache.rows.clone();
    let verified = cache.verified.clone();
    cache
        .writer()
        .unwrap()
        .execute_batch(
            "CREATE TEMP TRIGGER refuse_pin BEFORE UPDATE OF epoch ON pin
         WHEN NEW.epoch='e2' BEGIN SELECT RAISE(ABORT,'pin not written'); END;",
        )
        .unwrap();
    assert!(matches!(
        cache.identify("host", "e2", "changed"),
        Err(Fault::Storage)
    ));
    let check = |c: &Cache| {
        assert_eq!(c.epoch, "e1");
        assert_eq!(c.machine, "desk");
        assert_eq!(c.cursor, "s7");
        assert_eq!(c.verified, verified);
        assert_eq!(c.rows, snapshot);
        assert_eq!(c.drafts["c2"], first);
        assert!(archived(c).is_empty());
    };
    check(&cache);
    drop(cache);
    check(&open(&home));
}

#[test]
fn scope_loss_purges_every_epoch_even_if_the_first_delete_fails() {
    for fail in [false, true] {
        let home = Home::new();
        let mut cache = open(&home);
        cache.identify("host", "e1", "desk").unwrap();
        let first = draft(&mut cache, "old");
        let pair = cache
            .save(
                "c2".into(),
                Some(first.rev),
                first.text,
                Some("unsaved".into()),
            )
            .unwrap();
        cache.identify("host", "e2", "desk").unwrap();
        assert_empty(&cache);
        assert_eq!(archived(&cache), vec![("e1".to_owned(), pair)]);
        let next = draft(&mut cache, "recent");
        cache
            .save("c2".into(), Some(next.rev), next.text, Some("new".into()))
            .unwrap();
        assert_eq!(archived(&cache).len(), 1);
        if fail {
            cache
                .writer()
                .unwrap()
                .execute_batch(
                    "CREATE TEMP TRIGGER refuse_purge BEFORE DELETE ON archived_local
                 BEGIN SELECT RAISE(ABORT,'archive not erased'); END;",
                )
                .unwrap();
        }
        assert_eq!(cache.purge().is_err(), fail);
        assert_empty(&cache);
        assert_eq!(cache.permit.exists(), !fail);
        if fail {
            // The database transaction rolled back. The missing restoration
            // permit must force its completion before anyone reads a draft.
            assert_eq!(archived(&cache).len(), 1);
            let live: i64 = cache
                .writer()
                .unwrap()
                .query_row("SELECT count(*) FROM local", [], |r| r.get(0))
                .unwrap();
            assert_eq!(live, 1);
        }
        drop(cache);
        let cache = open(&home);
        assert_empty(&cache);
        assert_eq!(cache.host, "host");
        assert!(cache.epoch.is_empty() && archived(&cache).is_empty());
    }
}

#[test]
fn a_second_writer_reports_contention_instead_of_damage() {
    let home = Home::new();
    let _writer = open(&home);
    assert!(matches!(
        Cache::open(&home.0, "installation"),
        Err(Fault::Busy)
    ));
    let locked = rusqlite::ffi::Error::new(rusqlite::ffi::SQLITE_LOCKED);
    let failure = rusqlite::Error::SqliteFailure(locked, None);
    assert!(matches!(Fault::from(failure), Fault::Busy));
}

#[test]
fn bootstrap_recovers_a_zero_byte_file_from_the_first_open() {
    let home = Home::new();
    let dir = home.0.join("preview-cache");
    DirBuilder::new().mode(0o700).create(&dir).unwrap();
    let path = dir.join("copy.sqlite");
    OpenOptions::new()
        .write(true)
        .mode(0o600)
        .create_new(true)
        .open(&path)
        .unwrap();
    // A failed schema transaction leaves the same file as a stop just
    // after create_new. Neither one establishes an identity.
    {
        let mut db = Connection::open(&path).unwrap();
        let tx = db.transaction().unwrap();
        tx.execute_batch("CREATE TABLE pin (id INTEGER);").unwrap();
        tx.rollback().unwrap();
    }
    assert_eq!(path.metadata().unwrap().len(), 0);
    let mut cache = open(&home);
    cache.identify("host", "epoch", "desk").unwrap();
    drop(cache);
    assert_eq!(open(&home).host, "host");
}

#[test]
fn bootstrap_never_resets_an_established_pin() {
    for missing_permit in [true, false] {
        let home = Home::new();
        let mut cache = open(&home);
        cache.identify("host", "epoch", "desk").unwrap();
        drop(cache);
        let dir = home.0.join("preview-cache");
        if missing_permit {
            fs::remove_file(dir.join("restore")).unwrap();
        }
        fs::OpenOptions::new()
            .write(true)
            .truncate(true)
            .open(dir.join("copy.sqlite"))
            .unwrap();
        assert!(matches!(
            Cache::open(&home.0, "installation"),
            Err(Fault::Storage)
        ));
    }
}

#[test]
fn a_reopened_cursor_remembers_the_form_projection_and_the_draft() {
    let home = Home::new();
    let mut cache = open(&home);
    cache.identify("h", "e", "desk").unwrap();
    let draft = draft(&mut cache, "keep on both projections");
    for forms in [true, false] {
        cache
            .publish(Rows::new(), "same".into(), Some(forms))
            .unwrap();
        drop(cache);
        cache = open(&home);
        assert_eq!(cache.cursor, "same");
        assert_eq!(cache.forms, forms);
        assert_eq!(cache.drafts["c2"], draft);
    }
}
