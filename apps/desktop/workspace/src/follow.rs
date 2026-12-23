//! Only this thread touches the helper. Never hold the cache lock across
//! socket I/O, including point reads needed to repair an append.
use crate::{
    answers,
    reads::{self, Page},
    records::{self, Rows},
    window::Parts,
    wire::{Connection, Error, Read},
    Core, Job,
};
use serde_json::{json, Value};
use std::{
    collections::HashSet,
    path::{Path, PathBuf},
    sync::{
        mpsc::{Receiver, TryRecvError},
        Mutex, Weak,
    },
    thread,
    time::Duration,
};
use uuid::Uuid;

type Shared = Weak<Mutex<Core>>;
fn with<T>(shared: &Shared, f: impl FnOnce(&mut Core) -> T) -> Result<T, Error> {
    let core = shared.upgrade().ok_or(Error::Offline)?;
    let mut inner = core.lock().map_err(|_| Error::Offline)?;
    Ok(f(&mut inner))
}

pub(super) fn run(home: PathBuf, shared: Shared, jobs: Receiver<Job>) {
    let mut refresh = false;
    let mut delay = Duration::from_millis(100);
    while shared.strong_count() != 0 {
        let result = connect(&home, &shared, &jobs, &mut refresh, &mut delay);
        let mut phase = "offline";
        match result {
            Err(Error::Scope) => {
                refresh = true;
                if !matches!(
                    with(&shared, |core| {
                        core.invalidate("scope");
                        core.cache.purge()
                    }),
                    Ok(Ok(()))
                ) {
                    break;
                }
            }
            Err(Error::Expired | Error::Invalid | Error::Limit) => {
                refresh = true;
                phase = "refreshing";
            }
            Err(Error::Unsupported) => phase = "unsupported",
            _ => (),
        }
        if with(&shared, |core| {
            core.generation += 1;
            core.phase(phase);
        })
        .is_err()
        {
            return;
        }
        thread::sleep(delay);
        delay = (delay * 2).min(Duration::from_secs(5));
    }
}

fn connect(
    home: &Path,
    shared: &Shared,
    jobs: &Receiver<Job>,
    refresh: &mut bool,
    delay: &mut Duration,
) -> Result<(), Error> {
    let (mut socket, open) = Connection::connect(home)?;
    let cursor = with(shared, |core| {
        if !core.cache.host.is_empty() && core.cache.host != open.host_id {
            if !core
                .change
                .as_ref()
                .is_some_and(|c| c["newHostId"] == open.host_id)
            {
                let change = json!({"type":"helperChange","knownHostId":core.cache.host,
                    "newHostId":open.host_id,"encounter":Uuid::new_v4().to_string()});
                for stream in core.windows.values_mut() {
                    stream.mismatch(change.clone());
                }
                core.change = Some(change);
            }
            return Err(Error::Stale);
        }
        core.change = None;
        if !core.cache.epoch.is_empty() && core.cache.epoch != open.epoch {
            core.invalidate("epoch");
        }
        core.cache
            .identify(&open.host_id, &open.epoch, &open.machine)
            .map_err(|_| Error::Offline)?;
        if *refresh || core.cache.cursor.is_empty() || core.cache.forms != open.forms {
            core.phase("refreshing");
            Ok(String::new())
        } else {
            Ok(core.cache.cursor.clone())
        }
    })??;
    let after = if cursor.is_empty() {
        let (mut rows, cursor) = snapshot(&mut socket, shared)?;
        if !open.forms {
            records::legacy(&mut rows);
        }
        with(shared, |core| {
            let replacing = !core.cache.cursor.is_empty();
            core.cache
                .publish(rows, cursor.clone(), Some(open.forms))
                .map_err(|_| Error::Offline)?;
            if replacing {
                core.invalidate("refresh");
            } else {
                let copy = Parts::copy(&core.cache, core.state());
                for stream in core.windows.values_mut().filter(|s| s.active()) {
                    stream.copy(copy.clone());
                }
            }
            Ok::<(), Error>(())
        })??;
        *refresh = false;
        cursor
    } else {
        cursor
    };
    socket.follow(&after)?;
    *delay = Duration::from_millis(100);
    with(shared, |core| core.phase("following"))?;
    loop {
        match jobs.try_recv() {
            Ok(Job::Read(job)) => reads::serve(&mut socket, shared, job)?,
            Ok(Job::Answer(job)) => answers::serve(&mut socket, shared, job)?,
            Err(TryRecvError::Disconnected) => return Ok(()),
            Err(TryRecvError::Empty) => (),
        }
        if let Some(event) = socket.poll(Duration::from_millis(12))? {
            apply(&mut socket, shared, event)?;
        }
    }
}

fn snapshot(socket: &mut Connection, shared: &Shared) -> Result<(Rows, String), Error> {
    let mut seen = HashSet::new();
    let mut rows = Rows::new();
    let mut page = None;
    let mut cursor = String::new();
    let mut bytes = 0;
    loop {
        if shared.strong_count() == 0 {
            return Err(Error::Offline);
        }
        let raw = socket.read(Read::Snapshot { page })?;
        bytes += raw.to_string().len();
        if bytes > 128 << 20 {
            return Err(Error::Limit);
        }
        let result = Page::parse(raw)?;
        if !cursor.is_empty() && result.cursor != cursor {
            return Err(Error::Invalid);
        }
        cursor = result.cursor;
        for (index, item) in result.items.into_iter().enumerate() {
            let (key, row) = records::decode(item);
            if row["kind"] == "unreadable" {
                eprintln!("Unreadable snapshot entry at index {index}");
            }
            let key = key.unwrap_or_else(|| records::unidentified(&rows));
            if rows.insert(key, row).is_some() {
                return Err(Error::Invalid);
            }
        }
        match result.next {
            None => break,
            Some(next) if seen.len() < 4096 && seen.insert(next.clone()) => page = Some(next),
            _ => return Err(Error::Invalid),
        }
    }
    records::trim(&mut rows);
    Ok((rows, cursor))
}

pub(super) fn drain(socket: &mut Connection, shared: &Shared) -> Result<(), Error> {
    let mut count = 0;
    while let Some(event) = socket.queued_event() {
        count += 1;
        if count > 64 {
            return Err(Error::Expired);
        }
        apply(socket, shared, event)?;
    }
    Ok(())
}

pub(super) fn apply(socket: &mut Connection, shared: &Shared, event: Value) -> Result<(), Error> {
    if let Some(reason) = event["reset"].as_str() {
        return Err(if reason == "scope_changed" {
            Error::Scope
        } else {
            Error::Expired
        });
    }
    let (mut rows, cursor) = with(shared, |core| {
        (core.cache.rows.clone(), core.cache.cursor.clone())
    })?;
    let mut failure = None;
    let growth = records::apply(&mut rows, &cursor, &event, |conversation, id| {
        let read = Read::Message {
            conversation: conversation.into(),
            id: id.into(),
        };
        match socket.read(read).and_then(Page::parse) {
            Ok(mut page) if page.next.is_none() && page.items.len() == 1 => page.items.pop(),
            Err(e) => {
                failure = Some(e);
                None
            }
            _ => None,
        }
    })
    .map_err(|_| match failure {
        Some(Error::Scope) => Error::Scope,
        _ => Error::Expired,
    })?;
    let next = event["cursor"].as_str().ok_or(Error::Invalid)?;
    if next == cursor {
        return Ok(());
    }
    with(shared, |core| {
        // A window may have paged past the cache's last 100 messages.
        // Preserve explicit mutations there, even when the committed
        // working set has no such row on either side of this event.
        if !core.cache.forms {
            records::legacy(&mut rows);
        }
        core.pending.update(&core.cache.rows, &rows, growth);
        for raw in event["remove"].as_array().ok_or(Error::Invalid)? {
            let key: records::Key =
                serde_json::from_value(raw.clone()).map_err(|_| Error::Invalid)?;
            if key.kind == "message" {
                core.removed.insert(key.id.clone());
                for stream in core.windows.values_mut() {
                    stream.seen.remove(&key.id);
                }
            }
            core.pending.remove(key);
        }
        for raw in event["put"].as_array().ok_or(Error::Invalid)? {
            if raw["kind"] == "message" {
                if let Some(id) = raw["id"].as_str() {
                    core.removed.remove(id);
                    for stream in core.windows.values_mut() {
                        if stream
                            .seen
                            .get(id)
                            .is_some_and(|(rev, _)| raw["rev"] != rev.as_str())
                        {
                            stream.seen.remove(id);
                        }
                    }
                }
            }
        }
        // Eviction only bounds future copies. Existing readers retain
        // their rows and run markers until a wire removal reaches them.
        records::trim(&mut rows);
        if core.cache.publish(rows, next.into(), None).is_err() {
            core.pending = Default::default();
            core.invalidate("refresh");
            return Err(Error::Expired);
        }
        Ok(())
    })?
}
