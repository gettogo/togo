//! Closing a window or quitting waits at most two seconds for drafts to
//! reach the disk. The page gets the `togo:closing` event, saves at once and
//! keeps `globalThis.togoSaving` true until every save has its reply. The
//! native side asks for that flag until it clears or the time is up; a page
//! that never sets it closes straight away.

use crate::windows;
use std::{
    collections::HashSet,
    sync::{
        atomic::{AtomicBool, Ordering},
        mpsc, Mutex,
    },
    thread,
    time::{Duration, Instant},
};
use tauri::{AppHandle, Runtime, WebviewWindow};

pub const WAIT: Duration = Duration::from_secs(2);
const POLL: Duration = Duration::from_millis(40);
const ANNOUNCE: &str = "window.dispatchEvent(new CustomEvent('togo:closing'))";
const ASK: &str = "globalThis.togoSaving === true";

static QUITTING: AtomicBool = AtomicBool::new(false);
static CLOSING: Mutex<Option<HashSet<String>>> = Mutex::new(None);

fn claim(label: &str) -> bool {
    let mut set = CLOSING.lock().unwrap_or_else(|e| e.into_inner());
    set.get_or_insert_with(HashSet::new)
        .insert(label.to_owned())
}

/// Closes one window after its drafts settle. A second request while it
/// waits is ignored.
pub fn close<R: Runtime>(window: WebviewWindow<R>) {
    if QUITTING.load(Ordering::SeqCst) || !claim(window.label()) {
        return;
    }
    thread::spawn(move || {
        settle(std::slice::from_ref(&window), Instant::now() + WAIT);
        windows::remember(&window);
        let _ = window.destroy();
        if let Some(set) = CLOSING.lock().unwrap_or_else(|e| e.into_inner()).as_mut() {
            set.remove(window.label());
        }
    });
}

/// Quits after every window's drafts settle, sharing one deadline, then
/// calls `finish`. Returns false if a quit is already under way.
pub fn quit<R: Runtime>(
    app: AppHandle<R>,
    finish: impl FnOnce(&AppHandle<R>) + Send + 'static,
) -> bool {
    if QUITTING.swap(true, Ordering::SeqCst) {
        return false;
    }
    let all: Vec<_> = tauri::Manager::webview_windows(&app)
        .into_values()
        .collect();
    let front = windows::front(&app);
    thread::spawn(move || {
        settle(&all, Instant::now() + WAIT);
        if let Some(window) = front {
            windows::remember(&window);
        }
        finish(&app);
    });
    true
}

/// What the wait needs from a page: tell it the window is closing, and
/// ask whether a save is still in flight. Both return false once the page
/// is gone.
pub trait Page {
    fn announce(&self) -> bool;
    fn ask(&self, reply: Box<dyn Fn(bool) + Send>) -> bool;
}

impl<R: Runtime> Page for WebviewWindow<R> {
    fn announce(&self) -> bool {
        self.eval(ANNOUNCE).is_ok()
    }

    fn ask(&self, reply: Box<dyn Fn(bool) + Send>) -> bool {
        self.eval_with_callback(ASK, move |answer| reply(answer.trim() == "true"))
            .is_ok()
    }
}

/// Returns when no page reports a save in flight or the deadline passes.
/// A page that does not answer counts as still saving.
pub fn settle<P: Page>(pages: &[P], deadline: Instant) -> Duration {
    let start = Instant::now();
    let mut pending: Vec<&P> = pages.iter().filter(|p| p.announce()).collect();
    while !pending.is_empty() && Instant::now() < deadline {
        let (tx, rx) = mpsc::channel();
        for (index, page) in pending.iter().enumerate() {
            let reply = tx.clone();
            if !page.ask(Box::new(move |saving| {
                let _ = reply.send((index, saving));
            })) {
                // The page is gone; nothing more can be saved from it.
                let _ = tx.send((index, false));
            }
        }
        drop(tx);
        let mut busy = vec![true; pending.len()];
        let mut answers = 0;
        while answers < pending.len() {
            let left = deadline.saturating_duration_since(Instant::now());
            match rx.recv_timeout(left) {
                Ok((index, saving)) => {
                    busy[index] = saving;
                    answers += 1;
                }
                Err(_) => break,
            }
        }
        let mut index = 0;
        pending.retain(|_| {
            index += 1;
            busy[index - 1]
        });
        if !pending.is_empty() {
            thread::sleep(POLL.min(deadline.saturating_duration_since(Instant::now())));
        }
    }
    start.elapsed()
}
