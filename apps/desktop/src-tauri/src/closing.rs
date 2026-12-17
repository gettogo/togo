//! Closing a window or quitting waits at most two seconds for drafts to
//! reach the disk. The page gets `togo:closing`, stops editing and saves.
//! `globalThis.togoSaving` stays true until every draft is acknowledged as
//! it stands or its own time is up; `globalThis.togoUnsaved` then lists
//! what was not saved. If anything is unsaved when the wait ends, a sheet
//! asks once; Cancel sends `togo:closing-cancelled` and editing returns.
//! A logout or shutdown never waits on a person: it ends after the two
//! seconds and says on stderr that a draft was lost, without its text.

use crate::{notice, windows};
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
const CANCELLED: &str = "window.dispatchEvent(new CustomEvent('togo:closing-cancelled'))";
// A page without these flags has nothing to save and answers "saved".
const ASK: &str = "globalThis.togoSaving === true ? 'saving' \
    : (Array.isArray(globalThis.togoUnsaved) && globalThis.togoUnsaved.length > 0) \
    ? 'unsaved' : 'saved'";

static QUITTING: AtomicBool = AtomicBool::new(false);
static CLOSING: Mutex<Option<HashSet<String>>> = Mutex::new(None);

fn claim(label: &str) -> bool {
    let mut set = CLOSING.lock().unwrap_or_else(|e| e.into_inner());
    set.get_or_insert_with(HashSet::new)
        .insert(label.to_owned())
}

fn release(label: &str) {
    if let Some(set) = CLOSING.lock().unwrap_or_else(|e| e.into_inner()).as_mut() {
        set.remove(label);
    }
}

/// What a page says about its drafts.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Answer {
    Saving,
    Saved,
    Unsaved,
}

impl Answer {
    /// The callback gets the result as JSON, a quoted string here.
    pub fn parse(raw: &str) -> Self {
        match raw.trim().trim_matches('"') {
            "saved" => Answer::Saved,
            "unsaved" => Answer::Unsaved,
            _ => Answer::Saving,
        }
    }
}

/// What the wait needs from a page: tell it the window is closing, and ask
/// how its drafts stand. Both return false once the page is gone.
pub trait Page {
    fn announce(&self) -> bool;
    fn ask(&self, reply: Box<dyn Fn(Answer) + Send>) -> bool;
}

impl<R: Runtime> Page for WebviewWindow<R> {
    fn announce(&self) -> bool {
        self.eval(ANNOUNCE).is_ok()
    }

    fn ask(&self, reply: Box<dyn Fn(Answer) + Send>) -> bool {
        self.eval_with_callback(ASK, move |raw| reply(Answer::parse(&raw)))
            .is_ok()
    }
}

pub struct Settled {
    /// Indexes of pages with a draft not saved, or still saving, or silent
    /// when the time was up.
    pub unsaved: Vec<usize>,
}

/// Returns when every page has answered saved or unsaved, or the deadline
/// passes. A page that is gone has nothing left to save.
pub fn settle<P: Page>(pages: &[P], deadline: Instant) -> Settled {
    let mut pending: Vec<usize> = (0..pages.len()).filter(|&i| pages[i].announce()).collect();
    let mut unsaved = Vec::new();
    while !pending.is_empty() && Instant::now() < deadline {
        let (tx, rx) = mpsc::channel();
        for (slot, &index) in pending.iter().enumerate() {
            let reply = tx.clone();
            let asked = pages[index].ask(Box::new(move |answer| {
                let _ = reply.send((slot, answer));
            }));
            if !asked {
                let _ = tx.send((slot, Answer::Saved));
            }
        }
        drop(tx);
        let mut answers = vec![None; pending.len()];
        for _ in 0..pending.len() {
            let left = deadline.saturating_duration_since(Instant::now());
            match rx.recv_timeout(left) {
                Ok((slot, answer)) => answers[slot] = Some(answer),
                Err(_) => break,
            }
        }
        let mut next = Vec::new();
        for (slot, &index) in pending.iter().enumerate() {
            match answers[slot] {
                Some(Answer::Saved) => {}
                Some(Answer::Unsaved) => unsaved.push(index),
                Some(Answer::Saving) | None => next.push(index),
            }
        }
        pending = next;
        if !pending.is_empty() {
            thread::sleep(POLL.min(deadline.saturating_duration_since(Instant::now())));
        }
    }
    unsaved.extend(pending);
    unsaved.sort_unstable();
    Settled { unsaved }
}

/// Closes one window after its drafts settle, asking first if one could
/// not be saved. A second request while it waits or asks is ignored.
pub fn close<R: Runtime>(window: WebviewWindow<R>) {
    if QUITTING.load(Ordering::SeqCst) || !claim(window.label()) {
        return;
    }
    thread::spawn(move || {
        let settled = settle(std::slice::from_ref(&window), Instant::now() + WAIT);
        if settled.unsaved.is_empty() {
            return gone(&window);
        }
        let target = window.clone();
        notice::ask_unsaved(&window, notice::Ending::Close, move |anyway| {
            if anyway {
                gone(&target);
            } else {
                let _ = target.eval(CANCELLED);
                release(target.label());
            }
        });
    });
}

fn gone<R: Runtime>(window: &WebviewWindow<R>) {
    windows::remember(window);
    let _ = window.destroy();
    release(window.label());
}

/// Quits after every window's drafts settle, sharing one deadline. If a
/// draft could not be saved a person is asked, except for a logout or
/// shutdown (`system`). `finish` gets true to end the app and false when
/// the quit was cancelled. Returns false if a quit is already under way.
pub fn quit<R: Runtime>(
    app: AppHandle<R>,
    system: bool,
    finish: impl FnOnce(&AppHandle<R>, bool) + Send + 'static,
) -> bool {
    if QUITTING.swap(true, Ordering::SeqCst) {
        return false;
    }
    let all: Vec<_> = tauri::Manager::webview_windows(&app)
        .into_values()
        .collect();
    thread::spawn(move || {
        let settled = settle(&all, Instant::now() + WAIT);
        let end = |app: &AppHandle<R>| {
            if let Some(window) = windows::front(app) {
                windows::remember(&window);
            }
        };
        if settled.unsaved.is_empty() {
            end(&app);
            return finish(&app, true);
        }
        if system {
            eprintln!(
                "togo-preview: quitting for the system with {} window(s) holding a draft that was not saved",
                settled.unsaved.len()
            );
            end(&app);
            return finish(&app, true);
        }
        let asked = all[settled.unsaved[0]].clone();
        notice::ask_unsaved(&asked, notice::Ending::Quit, move |anyway| {
            if anyway {
                end(&app);
                finish(&app, true);
            } else {
                for window in &all {
                    let _ = window.eval(CANCELLED);
                }
                QUITTING.store(false, Ordering::SeqCst);
                finish(&app, false);
            }
        });
    });
    true
}
