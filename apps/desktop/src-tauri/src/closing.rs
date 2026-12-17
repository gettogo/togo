//! Carries out the ending state (ending.rs) on real windows: announces a
//! numbered attempt to each page, reads its answer for that number,
//! destroys windows, asks the person and ends the app. The page keeps
//! `globalThis.togoClosing = { attempt, saving, unsaved }` for the attempt
//! it was last given; only `saving: false` with an empty `unsaved` list
//! for the same number counts as saved.
//!
//! The machine's lock is never held while calling into Tauri: destroying a
//! window comes back here as `gone`.

use crate::{
    ending::{Effect, Machine, Report},
    notice, windows,
};
use std::{
    sync::{
        atomic::{AtomicBool, Ordering},
        Mutex, MutexGuard,
    },
    thread,
    time::{Duration, Instant},
};
use tauri::{AppHandle, Manager, Runtime, WebviewWindow};

const POLL: Duration = Duration::from_millis(40);

type Finish = Box<dyn FnOnce(bool) + Send>;

static MACHINE: Mutex<Option<Machine>> = Mutex::new(None);
// Everyone waiting for the outcome of the quit under way.
static FINISH: Mutex<Vec<Finish>> = Mutex::new(Vec::new());
static TICKING: AtomicBool = AtomicBool::new(false);

fn with<T>(f: impl FnOnce(&mut Machine) -> T) -> T {
    let mut guard: MutexGuard<'_, Option<Machine>> =
        MACHINE.lock().unwrap_or_else(|e| e.into_inner());
    f(guard.get_or_insert_with(Machine::default))
}

fn announce(attempt: u64) -> String {
    format!("window.dispatchEvent(new CustomEvent('togo:closing', {{ detail: {{ attempt: {attempt} }} }}))")
}

fn cancelled(attempt: u64) -> String {
    format!("window.dispatchEvent(new CustomEvent('togo:closing-cancelled', {{ detail: {{ attempt: {attempt} }} }}))")
}

fn ask(attempt: u64) -> String {
    format!(
        "(() => {{ const c = globalThis.togoClosing; \
         if (!c || c.attempt !== {attempt}) return 'unknown'; \
         if (c.saving === true) return 'saving'; \
         if (c.saving !== false || !Array.isArray(c.unsaved)) return 'unknown'; \
         return c.unsaved.length === 0 ? 'saved' : 'unsaved'; }})()"
    )
}

/// The callback gets the result as JSON, a quoted string here.
pub fn parse(raw: &str) -> Report {
    match raw.trim() {
        "\"saved\"" => Report::Saved,
        "\"unsaved\"" => Report::Unsaved,
        "\"saving\"" => Report::Saving,
        _ => Report::Unknown,
    }
}

pub fn opened(label: &str) {
    with(|m| m.opened(label));
}

pub fn may_open() -> bool {
    with(|m| m.may_open())
}

pub fn gone<R: Runtime>(app: &AppHandle<R>, label: &str) {
    let out = with(|m| m.gone(label, Instant::now()));
    apply(app, out);
}

/// The person closes a window.
pub fn close<R: Runtime>(window: &WebviewWindow<R>) {
    let app = window.app_handle().clone();
    let out = with(|m| m.close(window.label(), Instant::now()));
    apply(&app, out);
    watch(app);
}

/// The person or the system quits. `finish` gets true to end the app and
/// false when the quit was called off. Returns false if the quit was not
/// taken, because a person is answering a question first.
pub fn quit<R: Runtime>(
    app: AppHandle<R>,
    system: bool,
    finish: impl FnOnce(&AppHandle<R>, bool) + Send + 'static,
) -> bool {
    let (out, taken) = with(|m| {
        let out = m.quit(system, Instant::now());
        let taken = !m.may_open() || out.contains(&Effect::EndApp);
        (out, taken)
    });
    if taken {
        let handle = app.clone();
        FINISH
            .lock()
            .unwrap_or_else(|e| e.into_inner())
            .push(Box::new(move |go| finish(&handle, go)));
    }
    apply(&app, out);
    watch(app);
    taken
}

fn outcome(go: bool) {
    let waiting: Vec<Finish> =
        std::mem::take(&mut *FINISH.lock().unwrap_or_else(|e| e.into_inner()));
    for finish in waiting {
        finish(go);
    }
}

fn apply<R: Runtime>(app: &AppHandle<R>, effects: Vec<Effect>) {
    for effect in effects {
        match effect {
            Effect::Announce { window, attempt } => {
                if let Some(w) = app.get_webview_window(&window) {
                    // A failed announcement leaves the window not known.
                    let _ = w.eval(announce(attempt));
                }
            }
            Effect::GiveBack { window, attempt } => {
                if let Some(w) = app.get_webview_window(&window) {
                    let _ = w.eval(cancelled(attempt));
                }
            }
            Effect::Ask { window, quit } => {
                let on = window.and_then(|w| app.get_webview_window(&w));
                let ending = if quit {
                    notice::Ending::Quit
                } else {
                    notice::Ending::Close
                };
                let handle = app.clone();
                notice::ask_unsaved(app, on, ending, move |anyway| {
                    let out = with(|m| m.chose(anyway));
                    apply(&handle, out);
                });
            }
            Effect::Destroy(window) => {
                if let Some(w) = app.get_webview_window(&window) {
                    windows::remember(&w);
                    let _ = w.destroy();
                }
            }
            Effect::EndApp => {
                if let Some(w) = windows::front(app) {
                    windows::remember(&w);
                }
                outcome(true);
            }
            Effect::QuitCancelled => outcome(false),
            Effect::Log(line) => eprintln!("{line}"),
        }
    }
}

/// Asks every waited page for its answer and moves time on, until the
/// ending is decided. One watcher at a time.
fn watch<R: Runtime>(app: AppHandle<R>) {
    if TICKING.swap(true, Ordering::SeqCst) {
        return;
    }
    thread::spawn(move || loop {
        while with(|m| m.busy()) {
            for (label, attempt) in with(|m| m.waiting()) {
                let Some(window) = app.get_webview_window(&label) else {
                    continue;
                };
                let handle = app.clone();
                let asked = window.eval_with_callback(ask(attempt), move |raw| {
                    let out = with(|m| m.reply(&label, attempt, parse(&raw), Instant::now()));
                    apply(&handle, out);
                });
                // A question that cannot be sent leaves the window not known.
                let _ = asked;
            }
            thread::sleep(POLL);
            let out = with(|m| m.tick(Instant::now()));
            apply(&app, out);
        }
        TICKING.store(false, Ordering::SeqCst);
        // An ending that began just now, after the last look, needs us.
        if !with(|m| m.busy()) || TICKING.swap(true, Ordering::SeqCst) {
            break;
        }
    });
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn only_the_exact_answers_are_read() {
        assert_eq!(parse("\"saved\""), Report::Saved);
        assert_eq!(parse("\"unsaved\""), Report::Unsaved);
        assert_eq!(parse("\"saving\""), Report::Saving);
        for other in ["\"unknown\"", "null", "", "saved", "true", "\"Saved\""] {
            assert_eq!(parse(other), Report::Unknown, "{other}");
        }
        assert!(ask(7).contains("c.attempt !== 7"));
        assert!(announce(7).contains("attempt: 7"));
        assert!(cancelled(7).contains("attempt: 7"));
    }
}
