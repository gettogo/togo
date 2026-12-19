//! Native desktop workspace. Only the six window commands in
//! bridge are registered. Neither the transport nor the cache is scriptable.
mod answers;
#[cfg(feature = "tauri")]
mod bridge;
mod cache;
mod follow;
mod reads;
mod records;
#[cfg(any(test, feature = "tauri"))]
mod startup;
mod window;
mod wire;
#[cfg(feature = "tauri")]
pub use bridge::register;
#[cfg(test)]
mod fixtures;
#[cfg(test)]
mod restart_tests;
#[cfg(test)]
mod tests;

use cache::{Cache, Fault};
use serde_json::{json, Value};
use std::{
    collections::HashMap,
    os::unix::ffi::OsStrExt,
    path::Path,
    sync::{
        mpsc::{self, Receiver, SyncSender},
        Arc, Mutex, MutexGuard,
    },
    thread,
    time::Duration,
};
use window::{Changes, Parts, Signal, Stream};

enum Job {
    Read(reads::Job),
    Answer(answers::Job),
}

struct Core {
    answering: std::collections::HashSet<String>,
    cache: Cache,
    phase: &'static str,
    change: Option<Value>,
    windows: HashMap<String, Stream>,
    pending: Changes,
    generation: u64,
    removed: std::collections::BTreeSet<String>,
}

impl Core {
    fn state(&self) -> Value {
        json!({"phase":self.phase,"machine":self.cache.machine,"verifiedAt":self.cache.verified})
    }

    fn phase(&mut self, phase: &'static str) {
        if self.phase == phase {
            return;
        }
        self.phase = phase;
        let state = self.state();
        for stream in self.windows.values_mut() {
            stream.connection(state.clone());
        }
    }

    fn flush(&mut self) {
        if let Some(batch) = self.pending.finish(&self.cache.cursor) {
            for stream in self.windows.values_mut() {
                stream.push(batch.clone());
            }
        }
    }

    fn invalidate(&mut self, reason: &'static str) {
        self.generation += 1;
        self.pending = Changes::default();
        self.removed.clear();
        for stream in self.windows.values_mut() {
            stream.invalidate(reason);
        }
    }

    fn stream(&mut self, window: &str, id: &str) -> Option<&mut Stream> {
        self.windows.get_mut(window).filter(|s| s.id == id)
    }

    fn subscribe(&mut self, window: &str) -> (String, Receiver<Signal>) {
        // A new copy already includes all committed edits. Finish any pending
        // growth first so that its suffix never goes to the new subscriber.
        self.flush();
        let (mut stream, rx) = Stream::new();
        if self.cache.cursor.is_empty() {
            stream.connection(self.state());
        } else {
            stream.copy(Parts::copy(&self.cache, self.state()));
        }
        if let Some(change) = &self.change {
            stream.mismatch(change.clone());
        }
        let id = stream.id.clone();
        self.windows.insert(window.into(), stream);
        (id, rx)
    }
}

#[derive(Clone)]
struct Workspace {
    core: Arc<Mutex<Core>>,
    jobs: SyncSender<Job>,
}

fn reply(id: &str, mut value: Value) -> Value {
    value["stream"] = json!(id);
    value
}

fn error(id: &str, kind: &str) -> Value {
    json!({"stream":id,"error":kind})
}

impl Workspace {
    fn start(home: &Path, installation: &str) -> Result<Self, Fault> {
        if !home.is_absolute()
            || home
                .components()
                .any(|c| c == std::path::Component::ParentDir)
        {
            return Err(Fault::Storage);
        }
        // Resolve the launcher path once. Both the socket and the database
        // use this target even if a launcher alias moves during reconnect.
        let resolved = home.canonicalize()?;
        if resolved.join("run/togo.sock").as_os_str().as_bytes().len() > 103 {
            return Err(Fault::Limit);
        }
        if resolved.ends_with(".togo")
            || std::env::var_os("HOME").is_some_and(|path| {
                let root = Path::new(&path);
                root.canonicalize().ok().as_ref() == Some(&resolved)
                    || root.join(".togo").canonicalize().ok().as_ref() == Some(&resolved)
            })
        {
            return Err(Fault::Storage);
        }
        let cache = Cache::open(&resolved, installation)?;
        let (jobs, rx) = mpsc::sync_channel(16);
        let core = Arc::new(Mutex::new(Core {
            cache,
            answering: Default::default(),
            phase: "connecting",
            change: None,
            windows: HashMap::new(),
            pending: Changes::default(),
            generation: 0,
            removed: Default::default(),
        }));
        let worker = Arc::downgrade(&core);
        let path = resolved;
        thread::Builder::new()
            .name("workspace-reader".into())
            .spawn(move || follow::run(path, worker, rx))?;
        let tick = Arc::downgrade(&core);
        thread::Builder::new()
            .name("workspace-events".into())
            .spawn(move || loop {
                thread::sleep(Duration::from_millis(16));
                let Some(core) = tick.upgrade() else {
                    break;
                };
                let Ok(mut state) = core.lock() else {
                    break;
                };
                state.flush();
            })?;
        Ok(Self { core, jobs })
    }

    fn lock(&self) -> MutexGuard<'_, Core> {
        self.core.lock().expect("workspace writer")
    }

    fn subscribe(&self, window: &str) -> (String, Receiver<Signal>) {
        self.lock().subscribe(window)
    }

    fn next(&self, window: &str, id: &str) -> Option<Value> {
        self.lock().stream(window, id)?.next()
    }

    fn disconnect(&self, window: &str, id: &str) {
        let mut core = self.lock();
        if core.stream(window, id).is_some() {
            core.windows.remove(window);
        }
    }

    fn ack(&self, window: &str, id: &str, seq: u64) -> Value {
        if self.lock().stream(window, id).is_some_and(|s| s.ack(seq)) {
            reply(id, json!({"ok":true}))
        } else {
            error(id, "stale")
        }
    }

    fn draft(
        &self,
        window: &str,
        id: &str,
        conversation: String,
        base: Option<String>,
        text: String,
        aside: Option<String>,
    ) -> Value {
        let mut core = self.lock();
        if !core.stream(window, id).is_some_and(|s| s.active()) {
            return error(id, "stale");
        }
        let absent = !core.cache.drafts.contains_key(&conversation);
        match core.cache.save(conversation, base, text, aside) {
            Ok(saved) => {
                let result = reply(id, json!({"saved":saved}));
                core.pending.save(saved);
                result
            }
            Err(Fault::Conflict(current)) => {
                if absent {
                    core.pending.save(current.clone());
                }
                reply(id, json!({"error":"conflict","current":current}))
            }
            Err(Fault::Storage) => error(id, "storage"),
            Err(Fault::Busy) => error(id, "busy"),
            Err(Fault::Limit) => error(id, "limit"),
            Err(Fault::Stale) => error(id, "stale"),
        }
    }
}
