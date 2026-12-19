use crate::{
    error,
    records::{self, Key},
    reply,
    wire::{Connection, Error, Read},
    Core, Workspace,
};
use serde::Deserialize;
use serde_json::{json, Value};
use std::{
    collections::HashSet,
    sync::{
        mpsc::{self, SyncSender},
        Mutex, Weak,
    },
    time::{Duration, Instant},
};

#[derive(Deserialize)]
pub(super) struct Page {
    pub cursor: String,
    pub items: Vec<Value>,
    pub next: Option<String>,
}

impl Page {
    pub fn parse(raw: Value) -> Result<Self, Error> {
        if raw
            .get("next")
            .is_some_and(|v| v.as_str().is_none_or(str::is_empty))
        {
            return Err(Error::Invalid);
        }
        let page: Self = serde_json::from_value(raw).map_err(|_| Error::Invalid)?;
        if page.cursor.is_empty() {
            return Err(Error::Invalid);
        }
        Ok(page)
    }
}

pub(super) enum Query {
    Older {
        conversation: String,
        before: String,
        page: Option<String>,
    },
    Body {
        id: String,
        rev: String,
    },
    Patch {
        id: String,
        rev: String,
    },
}

pub(super) struct Job {
    generation: u64,
    window: String,
    stream: String,
    query: Query,
    until: Instant,
    answer: SyncSender<Value>,
}

impl Core {
    fn authorize(
        &self,
        window: &str,
        id: &str,
        query: &Query,
    ) -> Result<Option<Value>, &'static str> {
        let stream = self
            .windows
            .get(window)
            .filter(|s| s.id == id && s.active() && !s.stopped)
            .ok_or("stale")?;
        match query {
            Query::Older {
                conversation,
                before,
                page,
            } => {
                if let Some(token) = page {
                    let (c, b) = stream.history.get(token).ok_or("stale")?;
                    if c != conversation || b != before {
                        return Err("stale");
                    }
                } else {
                    let (_, owner) = stream.seen.get(before).ok_or("stale")?;
                    if owner != conversation {
                        return Err("stale");
                    }
                }
            }
            Query::Body { id, rev } => {
                let (known, _) = stream.seen.get(id).ok_or("stale")?;
                if known != rev {
                    return Err("stale");
                }
                let key = Key {
                    kind: "message".into(),
                    id: id.clone(),
                };
                if let Some(row) = self.cache.rows.get(&key) {
                    if row["rev"] != *rev {
                        return Err("stale");
                    }
                    if let Some(text) = records::text(row) {
                        return Ok(Some(json!({"body":text,"rev":rev})));
                    }
                    if !row["bodyRef"].is_string() {
                        return Err("stale");
                    }
                }
            }
            Query::Patch { id, rev } => {
                if stream.changes.get(id) != Some(rev) {
                    return Err("stale");
                }
                // Unlike a message, a change is never outside the copy.
                let key = Key {
                    kind: "change".into(),
                    id: id.clone(),
                };
                let row = self.cache.rows.get(&key).ok_or("stale")?;
                if row["kind"] != "change" || row["rev"] != *rev {
                    return Err("stale");
                }
            }
        }
        if self.phase != "following" {
            return Err("offline");
        }
        Ok(None)
    }
}

impl Workspace {
    pub(super) fn read(&self, window: &str, id: &str, query: Query) -> Value {
        let (answer, rx) = mpsc::sync_channel(1);
        let generation;
        {
            let mut core = self.lock();
            match core.authorize(window, id, &query) {
                Ok(Some(inline)) => return reply(id, inline),
                Err(kind) => return error(id, kind),
                _ => (),
            }
            generation = core.generation;
            let stream = core.stream(window, id).expect("validated stream");
            if stream.reads >= 4 {
                return error(id, "busy");
            }
            let job = Job {
                generation,
                window: window.into(),
                stream: id.into(),
                query,
                until: Instant::now() + Duration::from_secs(20),
                answer,
            };
            if self.jobs.try_send(crate::Job::Read(job)).is_err() {
                return error(id, "busy");
            }
            stream.reads += 1;
        }
        let result = rx.recv_timeout(Duration::from_secs(20));
        let mut core = self.lock();
        let same = core.generation == generation;
        if let Some(stream) = core.stream(window, id) {
            stream.reads -= 1;
            if same && stream.active() {
                return result.unwrap_or_else(|_| error(id, "offline"));
            }
        }
        error(id, "stale")
    }
}

impl Job {
    fn valid(&self, core: &Core) -> bool {
        self.generation == core.generation
            && Instant::now() < self.until
            && core
                .authorize(&self.window, &self.stream, &self.query)
                .is_ok()
    }

    fn execute(&self, socket: &mut Connection, shared: &Weak<Mutex<Core>>) -> Result<Value, Error> {
        let check = || {
            if let Some(state) = shared.upgrade() {
                if state.lock().is_ok_and(|core| self.valid(&core)) {
                    return Ok(());
                }
            }
            Err(Error::Stale)
        };
        check()?;
        match &self.query {
            Query::Older {
                conversation,
                before,
                page,
            } => {
                let raw = socket.read(Read::Older {
                    conversation: conversation.clone(),
                    before: before.clone(),
                    page: page.clone(),
                })?;
                let result = Page::parse(raw)?;
                let mut seen = HashSet::new();
                let mut items = Vec::new();
                for raw in result.items {
                    let (key, row) = records::decode(raw);
                    if let Some(key) = key {
                        if key.kind != "message" || key.id == *before || !seen.insert(key.id) {
                            return Err(Error::Invalid);
                        }
                    }
                    if row["kind"] == "message" && row["conversationId"] != *conversation {
                        return Err(Error::Invalid);
                    }
                    items.push(row);
                }
                let mut out = json!({"items":items});
                if let Some(next) = result.next {
                    if Some(&next) == page.as_ref() {
                        return Err(Error::Invalid);
                    }
                    out["next"] = json!(next);
                }
                Ok(out)
            }
            Query::Body { id, rev } => {
                let read = |page| Read::Body {
                    id: id.clone(),
                    rev: rev.clone(),
                    page,
                };
                chunks(socket, check, "body", rev, read)
            }
            Query::Patch { id, rev } => {
                let read = |page| Read::Patch {
                    id: id.clone(),
                    rev: rev.clone(),
                    page,
                };
                chunks(socket, check, "patch", rev, read)
            }
        }
    }
}

// Each chunk is requested at the exact same revision. The helper cursor
// may change while unrelated rows advance.
fn chunks(
    socket: &mut Connection,
    check: impl Fn() -> Result<(), Error>,
    kind: &str,
    rev: &str,
    read: impl Fn(Option<String>) -> Read,
) -> Result<Value, Error> {
    let mut tokens = HashSet::new();
    let mut page = None;
    let mut body = String::new();
    loop {
        check()?;
        let raw = socket.read(read(page))?;
        let result = Page::parse(raw)?;
        if result.items.len() != 1 || result.items[0]["kind"] != kind {
            return Err(Error::Invalid);
        }
        let text = result.items[0]["text"].as_str().ok_or(Error::Invalid)?;
        if body.len() + text.len() > 16 << 20 {
            return Ok(json!({"error":"limit"}));
        }
        body.push_str(text);
        match result.next {
            None => return Ok(json!({"body":body,"rev":rev})),
            Some(next) if tokens.len() < 4096 && tokens.insert(next.clone()) => page = Some(next),
            _ => return Err(Error::Invalid),
        }
    }
}

pub(super) fn serve(
    socket: &mut Connection,
    shared: &Weak<Mutex<Core>>,
    job: Job,
) -> Result<(), Error> {
    let result = job.execute(socket, shared);
    // Interleaved notifications precede the RPC answer. Apply those events
    // before validating that the requested revision still exists.

    crate::follow::drain(socket, shared)?;

    let state = shared.upgrade().ok_or(Error::Offline)?;
    let mut core = state.lock().map_err(|_| Error::Offline)?;
    let valid = job.valid(&core);
    let id = &job.stream;
    let response = match result {
        Ok(_) if !valid => error(id, "stale"),
        Ok(mut out) => {
            if let Query::Older {
                conversation,
                before,
                page,
            } = &job.query
            {
                out["items"]
                    .as_array_mut()
                    .ok_or(Error::Invalid)?
                    .retain(|entry| {
                        let key = if entry["kind"] == "unreadable" {
                            &entry["key"]
                        } else {
                            entry
                        };
                        let Some(message) = key["id"].as_str() else {
                            return true;
                        };
                        if core.removed.contains(message) {
                            return false;
                        }
                        let live = Key {
                            kind: "message".into(),
                            id: message.into(),
                        };
                        core.cache
                            .rows
                            .get(&live)
                            .is_none_or(|row| row["rev"] == entry["rev"])
                    });
                let stream = core.stream(&job.window, id).ok_or(Error::Stale)?;
                for item in out["items"].as_array().ok_or(Error::Invalid)? {
                    stream.remember(item);
                }
                if let Some(page) = page {
                    stream.history.remove(page);
                }
                if let Some(token) = out["next"].as_str() {
                    stream
                        .history
                        .insert(token.into(), (conversation.clone(), before.clone()));
                }
            }
            reply(id, out)
        }
        Err(Error::Stale) => error(id, "stale"),
        Err(Error::Busy) => error(id, "busy"),
        Err(e) => {
            let kind = match e {
                Error::Limit => "limit",
                Error::Expired | Error::Scope => "stale",
                _ => "offline",
            };
            let _ = job.answer.send(error(id, kind));
            return Err(e);
        }
    };
    let _ = job.answer.send(response);
    Ok(())
}
