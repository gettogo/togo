//! The sole SQLite writer lives behind the same lock as the window streams.
//! Partial snapshots are staged in memory, never in the published tables.
use crate::records::{self, Key, Rows};
use chrono::Utc;
use rusqlite::{params, Connection, OpenFlags};
use serde::{Deserialize, Serialize};
use serde_json::Value;
use std::{
    collections::BTreeMap,
    fs::{self, DirBuilder, OpenOptions},
    io,
    os::unix::fs::{DirBuilderExt, MetadataExt, OpenOptionsExt},
    path::{Path, PathBuf},
    time::Duration,
};
use uuid::Uuid;

#[derive(Clone, Debug, Eq, PartialEq, Deserialize, Serialize)]
#[serde(rename_all = "camelCase")]
pub(crate) struct Local {
    pub conversation_id: String,
    pub rev: String,
    pub text: String,
    // Some("") is a conflicting clear. None means there is no conflict.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub aside: Option<String>,
}

#[derive(Debug)]
pub(crate) enum Fault {
    Conflict(Local),
    Busy,
    Storage,
    Stale,
    Limit,
}

impl From<rusqlite::Error> for Fault {
    fn from(error: rusqlite::Error) -> Self {
        use rusqlite::ErrorCode::{DatabaseBusy, DatabaseLocked};
        match error.sqlite_error_code() {
            Some(DatabaseBusy | DatabaseLocked) => Self::Busy,
            _ => Self::Storage,
        }
    }
}

impl From<io::Error> for Fault {
    fn from(_: io::Error) -> Self {
        Self::Storage
    }
}

#[derive(Default)]
pub(crate) struct Cache {
    db: Option<Connection>,
    permit: PathBuf,
    pub host: String,
    pub epoch: String,
    pub machine: String,
    pub cursor: String,
    pub forms: bool,
    pub verified: Option<String>,
    pub rows: Rows,
    pub drafts: BTreeMap<String, Local>,
}

fn verify(path: &Path, directory: bool) -> Result<(), Fault> {
    let info = fs::symlink_metadata(path)?;
    if info.uid() != unsafe { libc::geteuid() }
        || info.mode() & 0o077 != 0
        || if directory {
            !info.is_dir()
        } else {
            !info.is_file() || info.nlink() != 1
        }
    {
        return Err(Fault::Storage);
    }
    Ok(())
}

// Revocation must survive a failed SQLite commit (for example, no
// space for a rollback journal). A missing permit forces a purge before
// either offline copies or drafts can be opened. Keep the host pin.
fn create_marker(path: &Path) -> Result<(), Fault> {
    OpenOptions::new()
        .create_new(true)
        .write(true)
        .mode(0o600)
        .open(path)?
        .sync_all()?;
    fs::File::open(path.parent().ok_or(Fault::Storage)?)?.sync_all()?;
    Ok(())
}

fn marker_exists(path: &Path) -> Result<bool, Fault> {
    match fs::symlink_metadata(path) {
        Ok(_) => {
            verify(path, false)?;
            Ok(true)
        }
        Err(e) if e.kind() == io::ErrorKind::NotFound => Ok(false),
        Err(e) => Err(e.into()),
    }
}

fn clear_live(tx: &rusqlite::Transaction<'_>) -> Result<(), Fault> {
    tx.execute_batch(
        "DELETE FROM entries; DELETE FROM local;
        UPDATE version SET cursor='', verified=NULL, records=0;",
    )?;
    Ok(())
}

fn clear(db: &mut Connection) -> Result<(), Fault> {
    let tx = db.transaction()?;
    clear_live(&tx)?;
    tx.execute_batch("UPDATE pin SET epoch=''; DELETE FROM archived_local;")?;
    tx.commit()?;
    Ok(())
}

impl Cache {
    pub fn open(home: &Path, installation: &str) -> Result<Self, Fault> {
        if installation.is_empty() || installation.len() > 256 || !home.is_absolute() {
            return Err(Fault::Storage);
        }
        verify(home, true)?;
        let dir = home.join("preview-cache");
        match DirBuilder::new().mode(0o700).create(&dir) {
            Err(e) if e.kind() != io::ErrorKind::AlreadyExists => return Err(e.into()),
            _ => (),
        }
        verify(&dir, true)?;
        let file = dir.join("copy.sqlite");
        match OpenOptions::new()
            .create_new(true)
            .write(true)
            .mode(0o600)
            .open(&file)
        {
            Ok(_) => (),
            Err(e) if e.kind() == io::ErrorKind::AlreadyExists => (),
            Err(e) => return Err(e.into()),
        };
        verify(&file, false)?;
        let mut db = Connection::open_with_flags(
            &file,
            OpenFlags::SQLITE_OPEN_READ_WRITE | OpenFlags::SQLITE_OPEN_NOFOLLOW,
        )?;
        db.busy_timeout(Duration::from_millis(200))?;
        db.execute_batch(
            "PRAGMA secure_delete=ON; PRAGMA synchronous=FULL; PRAGMA locking_mode=EXCLUSIVE;",
        )?;
        let uid = unsafe { libc::geteuid() };
        let permit = dir.join("restore");
        let initialized = dir.join("initialized");
        // The process that created the file may not be the first writer.
        // Decide under the SQLite lock, after journal recovery. If setup
        // stopped before its first commit, SQLite leaves a zero-byte file.
        let tx = db.transaction_with_behavior(rusqlite::TransactionBehavior::Exclusive)?;
        let established = marker_exists(&initialized)?;
        let can_restore = marker_exists(&permit)?;
        let new = fs::symlink_metadata(&file)?.len() == 0;
        if new {
            if established || can_restore {
                return Err(Fault::Storage);
            }
            tx.execute_batch("
                CREATE TABLE pin (id INTEGER PRIMARY KEY CHECK(id=1), installation TEXT NOT NULL,
                    uid INTEGER NOT NULL, principal TEXT NOT NULL, host TEXT NOT NULL,
                    epoch TEXT NOT NULL, machine TEXT NOT NULL);
                CREATE TABLE version (id INTEGER PRIMARY KEY CHECK(id=1), cursor TEXT NOT NULL,
                    verified TEXT, records INTEGER NOT NULL);
                CREATE TABLE entries (kind TEXT, id TEXT, payload TEXT NOT NULL, PRIMARY KEY(kind,id));
                CREATE TABLE local (id TEXT PRIMARY KEY, rev TEXT NOT NULL, body TEXT NOT NULL);
                INSERT INTO version VALUES (1,'',NULL,0);")?;
            tx.execute(
                "INSERT INTO pin VALUES (1,?1,?2,'owner','','','')",
                params![installation, uid],
            )?;
        }
        tx.commit()?;
        // Exclusive locking mode retains the writer until the handle closes.
        let (host, mut epoch, machine): (String,String,String) = db.query_row(
            "SELECT host,epoch,machine FROM pin WHERE id=1 AND installation=?1 AND uid=?2 AND principal='owner'",
            params![installation,uid], |r| Ok((r.get(0)?, r.get(1)?, r.get(2)?)))?;
        // The pin already binds this entire file to one installation, user
        // and host. Preserve the old local table on upgrade. Only that table
        // supplies drafts to windows, even if a conversation ID is reused.
        let upgrade = db.transaction()?;
        upgrade.execute_batch(
            "CREATE TABLE IF NOT EXISTS archived_local (
                epoch TEXT NOT NULL, id TEXT NOT NULL, rev TEXT NOT NULL, body TEXT NOT NULL,
                PRIMARY KEY(epoch,id,rev));",
        )?;
        // Both live and archived drafts predate conflict recovery.
        for table in ["local", "archived_local"] {
            let present: bool = upgrade.query_row(
                "SELECT EXISTS(SELECT 1 FROM pragma_table_info(?1) WHERE name='aside')",
                [table],
                |row| row.get(0),
            )?;
            if !present {
                upgrade.execute_batch(&format!("ALTER TABLE {table} ADD COLUMN aside TEXT"))?;
            }
        }
        // A cursor spans two projections. A pre-forms copy is always
        // the first-question projection, even if it has no requests.
        if !upgrade.query_row(
            "SELECT EXISTS(SELECT 1 FROM pragma_table_info('version') WHERE name='forms')",
            [],
            |row| row.get::<_, bool>(0),
        )? {
            upgrade
                .execute_batch("ALTER TABLE version ADD COLUMN forms INTEGER NOT NULL DEFAULT 0")?;
        }
        upgrade.commit()?;
        // Unlike the revocable restoration permit, this marker survives
        // scope loss. Never rebuild an established but truncated pin.
        if !established {
            create_marker(&initialized)?;
        }
        if !can_restore {
            if !new {
                clear(&mut db)?;
                epoch.clear();
            }
            create_marker(&permit)?;
        }
        let mut drafts = BTreeMap::new();
        {
            let mut query = db.prepare("SELECT id,rev,body,aside FROM local")?;
            let mut rows = query.query([])?;
            while let Some(row) = rows.next()? {
                let local = Local {
                    conversation_id: row.get(0)?,
                    rev: row.get(1)?,
                    text: row.get(2)?,
                    aside: row.get(3)?,
                };
                if local.conversation_id.is_empty()
                    || local.rev.is_empty()
                    || too_long(&local.text, local.aside.as_deref())
                {
                    return Err(Fault::Storage);
                }
                drafts.insert(local.conversation_id.clone(), local);
            }
        }
        let mut cache = Self {
            permit,
            host,
            epoch,
            machine,
            drafts,
            ..Default::default()
        };
        let count: i64 = db.query_row("SELECT count(*) FROM entries", [], |r| r.get(0))?;
        let (cursor, verified, expected, forms): (String, Option<String>, i64, bool) = db
            .query_row(
                "SELECT cursor,verified,records,forms FROM version WHERE id=1",
                [],
                |r| Ok((r.get(0)?, r.get(1)?, r.get(2)?, r.get(3)?)),
            )?;
        if cache.host.is_empty() && !cache.epoch.is_empty()
            || cache.epoch.is_empty()
                && (!cursor.is_empty() || !cache.drafts.is_empty() || count != 0)
        {
            return Err(Fault::Storage);
        }
        if !cursor.is_empty() && expected == count {
            if let Some(rows) = restore(&db)? {
                cache.rows = rows;
                cache.cursor = cursor;
                cache.forms = forms;
                cache.verified = verified;
            }
        }
        cache.db = Some(db);
        Ok(cache)
    }

    fn writer(&mut self) -> Result<&mut Connection, Fault> {
        self.db.as_mut().ok_or(Fault::Storage)
    }

    pub fn identify(&mut self, host: &str, epoch: &str, machine: &str) -> Result<(), Fault> {
        if host.is_empty() || epoch.is_empty() || !self.host.is_empty() && host != self.host {
            return Err(Fault::Stale);
        }
        let switching = !self.epoch.is_empty() && self.epoch != epoch;
        let tx = self.writer()?.transaction()?;
        if switching {
            // Copy the acknowledged text with its original epoch. An error
            // writing even the new pin leaves the old live copy intact.
            tx.execute(
                "INSERT INTO archived_local(epoch,id,rev,body,aside)
                 SELECT p.epoch,d.id,d.rev,d.body,d.aside FROM local d CROSS JOIN pin p WHERE p.id=1",
                [],
            )?;
            clear_live(&tx)?;
        }
        if tx.execute(
            "UPDATE pin SET host=?1,epoch=?2,machine=?3 WHERE id=1",
            params![host, epoch, machine],
        )? != 1
        {
            return Err(Fault::Storage);
        }
        tx.commit()?;
        if switching {
            self.forget_live();
        }
        self.host = host.to_owned();
        self.epoch = epoch.to_owned();
        self.machine = machine.to_owned();
        Ok(())
    }

    fn forget_live(&mut self) {
        self.epoch.clear();
        self.rows.clear();
        self.cursor.clear();
        self.drafts.clear();
        self.verified = None;
    }

    pub fn purge(&mut self) -> Result<(), Fault> {
        self.forget_live();
        fs::remove_file(&self.permit)?;
        fs::File::open(self.permit.parent().ok_or(Fault::Storage)?)?.sync_all()?;
        clear(self.writer()?)?;
        create_marker(&self.permit)
    }

    // A snapshot commits the negotiated projection with its rows and
    // cursor. An incremental update keeps the same projection.
    pub fn publish(
        &mut self,
        rows: Rows,
        cursor: String,
        snapshot_forms: Option<bool>,
    ) -> Result<(), Fault> {
        let replace = snapshot_forms.is_some();
        let forms = snapshot_forms.unwrap_or(self.forms);
        if self.epoch.is_empty() || cursor.is_empty() {
            return Err(Fault::Stale);
        }
        let verified = Utc::now().to_rfc3339();
        let tx = self.db.as_mut().ok_or(Fault::Storage)?.transaction()?;
        if replace {
            tx.execute("DELETE FROM entries", [])?;
        } else {
            let mut remove = tx.prepare("DELETE FROM entries WHERE kind=?1 AND id=?2")?;
            for key in self.rows.keys().filter(|key| !rows.contains_key(*key)) {
                remove.execute(params![key.kind, key.id])?;
            }
        }
        {
            let mut insert = tx.prepare("INSERT OR REPLACE INTO entries VALUES (?1,?2,?3)")?;
            for (key, row) in &rows {
                if replace || self.rows.get(key) != Some(row) {
                    insert.execute(params![key.kind, key.id, row.to_string()])?;
                }
            }
        }
        tx.execute(
            "UPDATE version SET cursor=?1,verified=?2,records=?3,forms=?4",
            params![cursor, verified, rows.len(), forms],
        )?;
        tx.commit()?;
        self.cursor = cursor;
        self.forms = forms;
        self.rows = rows;
        self.verified = Some(verified);
        Ok(())
    }

    pub fn save(
        &mut self,
        id: String,
        base: Option<String>,
        text: String,
        aside: Option<String>,
    ) -> Result<Local, Fault> {
        if too_long(&text, aside.as_deref()) {
            return Err(Fault::Limit);
        }
        if !self.rows.contains_key(&Key {
            kind: "conversation".into(),
            id: id.clone(),
        }) {
            return Err(Fault::Stale);
        }
        let prior = self.drafts.get(&id);
        // Editing the aside requires the current pair and preserves its
        // primary text. Choosing a winner writes only the primary.
        let conflict = aside.is_some() && prior.is_none_or(|d| d.text != text);
        if prior.map(|d| &d.rev) != base.as_ref() || conflict {
            let current = match prior {
                Some(current) => current.clone(),
                // A stale editor needs a real revision against which it can
                // retry. Materialize the empty value, never the stale edit.
                None => self.save(id, None, String::new(), None)?,
            };
            return Err(Fault::Conflict(current));
        }
        let local = Local {
            conversation_id: id.clone(),
            rev: Uuid::new_v4().to_string(),
            text,
            aside,
        };
        self.writer()?.execute(
            "INSERT OR REPLACE INTO local(id,rev,body,aside) VALUES (?1,?2,?3,?4)",
            params![id, local.rev, local.text, local.aside],
        )?;
        self.drafts.insert(id, local.clone());
        Ok(local)
    }
}

fn too_long(text: &str, aside: Option<&str>) -> bool {
    text.len() > 65536 || aside.is_some_and(|value| value.len() > 65536)
}

fn restore(db: &Connection) -> Result<Option<Rows>, Fault> {
    let mut query = db.prepare("SELECT kind,id,payload FROM entries")?;
    let mut entries = query.query([])?;
    let mut rows = Rows::new();
    while let Some(entry) = entries.next()? {
        let key = Key {
            kind: entry.get(0)?,
            id: entry.get(1)?,
        };
        let Ok(row) = serde_json::from_str::<Value>(&entry.get::<_, String>(2)?) else {
            return Ok(None);
        };
        if row["kind"] == "unreadable" {
            if !(key.kind.is_empty() && row["key"].is_null())
                && row["key"] != serde_json::json!(key)
            {
                return Ok(None);
            }
        } else {
            let (identity, decoded) = records::decode(row.clone());
            if identity.as_ref() != Some(&key) || decoded != row {
                return Ok(None);
            }
        }
        rows.insert(key, row);
    }
    Ok(Some(rows))
}

#[cfg(test)]
mod tests;
