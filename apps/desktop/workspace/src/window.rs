//! Each subscriber pins a copy and consumes its own bounded queue.
//! Only a wake-up or a close signal crosses the thread boundary here.
use crate::{
    cache::{Cache, Local},
    records::{Key, Rows},
};
use serde_json::{json, Value};
use std::{
    collections::{BTreeMap, VecDeque},
    sync::{
        mpsc::{self, Receiver, SyncSender},
        Arc,
    },
};
use uuid::Uuid;

const EVENT: usize = 2 << 20;
const BACKLOG: usize = 4 << 20;
const BATCHES: usize = 32;

#[derive(Default)]
pub(crate) struct Changes {
    operations: BTreeMap<Key, (&'static str, Value)>,
    drafts: BTreeMap<String, Local>,
    dirty: bool,
}

impl Changes {
    pub fn save(&mut self, draft: Local) {
        self.dirty = true;
        self.drafts.insert(draft.conversation_id.clone(), draft);
    }

    pub fn remove(&mut self, key: Key) {
        self.operations.insert(key.clone(), ("remove", json!(key)));
        self.dirty = true;
    }

    pub fn update(&mut self, old: &Rows, new: &Rows, growth: Vec<Value>) {
        self.dirty = true;
        let mut suffixes = BTreeMap::new();
        for grow in growth {
            if let Ok(key) = serde_json::from_value::<Key>(grow["key"].clone()) {
                suffixes.insert(key, grow);
            }
        }
        for (key, row) in new {
            if old.get(key) == Some(row) {
                continue;
            }
            if let Some(mut grow) = suffixes.remove(key) {
                match self.operations.get(key) {
                    None => {
                        self.operations.insert(key.clone(), ("grow", grow));
                        continue;
                    }
                    Some(("grow", prior)) => {
                        let a = prior["text"].as_str().unwrap_or_default();
                        let b = grow["text"].as_str().unwrap_or_default();
                        grow["text"] = json!(format!("{a}{b}"));
                        grow["from"] = prior["from"].clone();
                        self.operations.insert(key.clone(), ("grow", grow));
                        continue;
                    }
                    _ => (),
                }
            }
            self.operations
                .insert(key.clone(), ("entries", row.clone()));
        }
    }

    pub fn finish(&mut self, cursor: &str) -> Option<Arc<Parts>> {
        if !self.dirty {
            return None;
        }
        let changes = std::mem::take(self);
        let ops = changes
            .operations
            .into_values()
            .chain(changes.drafts.into_values().map(|d| ("drafts", json!(d))));
        Some(Parts::split(
            json!({"type":"batch","cursor":cursor,"entries":[],"remove":[],"grow":[],"drafts":[]}),
            ops,
        ))
    }
}

pub(crate) struct Parts {
    pages: Vec<Value>,
    bytes: usize,
}

impl Parts {
    pub fn copy(cache: &Cache, state: Value) -> Arc<Self> {
        let ops = cache
            .rows
            .values()
            .map(|v| ("entries", v.clone()))
            .chain(cache.drafts.values().map(|d| ("drafts", json!(d))));
        Self::split(
            json!({"type":"copy","hostId":cache.host,"epoch":cache.epoch,
            "cursor":cache.cursor,"state":state,"entries":[],"drafts":[]}),
            ops,
        )
    }

    fn split(base: Value, ops: impl Iterator<Item = (&'static str, Value)>) -> Arc<Self> {
        // Reserve space for part, last, stream and the largest sequence number.
        let overhead = base.to_string().len() + 160;
        let mut page = base.clone();
        let mut pages = Vec::new();
        let mut used = overhead;
        let mut bytes = 0;
        for (name, value) in ops {
            let n = value.to_string().len() + 1;
            if used + n > EVENT && used > overhead {
                bytes += used;
                pages.push(page);
                page = base.clone();
                used = overhead;
            }
            page[name].as_array_mut().expect("event bucket").push(value);
            used += n;
        }
        pages.push(page);
        Arc::new(Self {
            pages,
            bytes: bytes + used,
        })
    }
}

pub(crate) enum Signal {
    Ready,
    Close,
}
pub(crate) struct Stream {
    pub id: String,
    pub reads: usize,
    seq: u64,
    outstanding: bool,
    wake: SyncSender<Signal>,
    signalled: bool,
    copy: Option<Arc<Parts>>,
    queue: VecDeque<Arc<Parts>>,
    bytes: usize,
    part: usize,
    reset: Option<&'static str>,
    retired: bool,
    pub stopped: bool,
    state: Option<Value>,
    change: Option<Value>,
    // A body read needs a revision that this stream actually saw.
    pub seen: BTreeMap<String, (String, String)>,
    // A patch read likewise: the change's revision as this stream saw it.
    pub changes: BTreeMap<String, String>,
    pub history: BTreeMap<String, (String, String)>,
}

impl Stream {
    pub fn new() -> (Self, Receiver<Signal>) {
        let (wake, rx) = mpsc::sync_channel(2);
        (
            Self {
                id: Uuid::new_v4().to_string(),
                seq: 0,
                outstanding: false,
                reads: 0,
                wake,
                signalled: false,
                copy: None,
                queue: VecDeque::new(),
                bytes: 0,
                part: 0,
                reset: None,
                retired: false,
                stopped: false,
                state: None,
                change: None,
                seen: BTreeMap::new(),
                changes: BTreeMap::new(),
                history: BTreeMap::new(),
            },
            rx,
        )
    }

    pub fn active(&self) -> bool {
        self.reset.is_none() && !self.retired
    }

    fn ping(&mut self) {
        if !self.outstanding && !self.retired && !self.signalled {
            self.signalled = true;
            let _ = self.wake.try_send(Signal::Ready);
        }
    }

    pub fn copy(&mut self, parts: Arc<Parts>) {
        self.copy = Some(parts);
        self.state = None;
        self.ping();
    }

    pub fn connection(&mut self, state: Value) {
        if state["phase"] == "following" {
            self.change = None;
            if self.stopped {
                self.invalidate("refresh");
                return;
            }
        }
        if self.stopped {
            return;
        }
        self.state = Some(json!({"type":"connection","state":state}));
        self.ping();
    }

    pub fn mismatch(&mut self, change: Value) {
        if self.stopped {
            return;
        }
        self.change = Some(change);
        self.ping();
    }

    pub fn push(&mut self, parts: Arc<Parts>) {
        if !self.active() || self.stopped {
            return;
        }
        if self.queue.len() == BATCHES || self.bytes + parts.bytes > BACKLOG {
            self.invalidate("lag");
            return;
        }
        self.bytes += parts.bytes;
        self.queue.push_back(parts);
        self.ping();
    }

    pub fn invalidate(&mut self, reason: &'static str) {
        self.copy = None;
        self.queue.clear();
        self.seen.clear();
        self.changes.clear();
        self.history.clear();
        self.bytes = 0;
        self.part = 0;
        self.reset = Some(reason);
        if matches!(reason, "scope" | "epoch") && (self.outstanding || self.retired) {
            self.retired = true;
            // A renderer that cannot take a privacy reset must be closed.
            let _ = self.wake.try_send(Signal::Close);
        } else {
            self.ping();
        }
    }

    pub fn ack(&mut self, seq: u64) -> bool {
        if !self.outstanding || seq != self.seq {
            return false;
        }
        self.outstanding = false;
        self.ping();
        true
    }

    pub fn remember(&mut self, entry: &Value) {
        if entry["kind"] == "message" {
            if let (Some(id), Some(rev), Some(conversation)) = (
                entry["id"].as_str(),
                entry["rev"].as_str(),
                entry["conversationId"].as_str(),
            ) {
                self.seen
                    .insert(id.into(), (rev.into(), conversation.into()));
            }
        } else if entry["kind"] == "change" {
            if let (Some(id), Some(rev)) = (entry["id"].as_str(), entry["rev"].as_str()) {
                self.changes.insert(id.into(), rev.into());
            }
        } else if entry["kind"] == "unreadable" {
            self.forget(&entry["key"]);
        }
    }

    fn forget(&mut self, key: &Value) {
        if let Some(id) = key["id"].as_str() {
            if key["kind"] == "message" {
                self.seen.remove(id);
            } else if key["kind"] == "change" {
                self.changes.remove(id);
            }
        }
    }

    fn part(&mut self) -> Option<Value> {
        let parts = self.copy.as_ref().or_else(|| self.queue.front())?;
        let mut page = parts.pages[self.part].clone();
        page["part"] = json!(self.part);
        self.part += 1;
        let last = self.part == parts.pages.len();
        page["last"] = json!(last);
        if last {
            self.part = 0;
            if self.copy.take().is_none() {
                self.bytes -= self.queue.pop_front()?.bytes;
            }
        }
        for entry in page["entries"].as_array()? {
            self.remember(entry);
        }
        if let Some(keys) = page["remove"].as_array() {
            for key in keys {
                self.forget(key);
            }
        }
        if let Some(growth) = page["grow"].as_array() {
            for grow in growth {
                if let Some(seen) = self.seen.get_mut(grow["key"]["id"].as_str()?) {
                    seen.0 = grow["rev"].as_str()?.into();
                }
            }
        }
        Some(page)
    }

    pub fn next(&mut self) -> Option<Value> {
        self.signalled = false;
        if self.outstanding || self.retired {
            return None;
        }
        let mut event = if let Some(reason) = self.reset {
            self.retired = true;
            json!({"type":"reset","reason":reason})
        } else if self.stopped {
            return None;
        } else if self.copy.is_some() {
            self.part()?
        } else {
            self.state
                .take()
                .or_else(|| self.change.take())
                .or_else(|| self.part())?
        };
        if event["type"] == "helperChange" {
            self.stopped = true;
            self.queue.clear();
            self.history.clear();
            self.seen.clear();
            self.changes.clear();
            self.bytes = 0;
        }
        self.seq += 1;
        self.outstanding = true;
        event["stream"] = json!(self.id);
        event["seq"] = json!(self.seq);
        Some(event)
    }
}
