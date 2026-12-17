//! Plain native messages: when the launch context is unusable, and when a
//! draft could not be saved on the way out.

use tauri::{Runtime, WebviewWindow};

const HEADING: &str = "Togo Preview cannot reach its helper";
const UNSAVED: &str = "A draft could not be saved.";
// Passed instead of a sheet response when the window was already gone.
#[cfg(target_os = "macos")]
const GONE: isize = isize::MIN;

/// What the person was doing when a draft could not be saved.
#[derive(Clone, Copy)]
pub enum Ending {
    Close,
    Quit,
}

impl Ending {
    fn button(self) -> &'static str {
        match self {
            Ending::Close => "Close Anyway",
            Ending::Quit => "Quit Anyway",
        }
    }

    fn detail(self) -> &'static str {
        match self {
            Ending::Close => "If you close the window now, its unsaved text is lost.",
            Ending::Quit => "If you quit now, the unsaved text is lost.",
        }
    }
}

#[cfg(target_os = "macos")]
fn sheet<R: Runtime>(
    window: &WebviewWindow<R>,
    build: impl FnOnce(&objc2_app_kit::NSAlert) + Send + 'static,
    done: Option<Box<dyn FnOnce(isize) + Send>>,
) -> bool {
    use block2::RcBlock;
    use objc2::MainThreadMarker;
    use objc2_app_kit::{NSAlert, NSWindow};
    use std::cell::Cell;

    let target = window.clone();
    window
        .run_on_main_thread(move || {
            let (Some(mtm), Ok(raw)) = (MainThreadMarker::new(), target.ns_window()) else {
                if let Some(done) = done {
                    done(GONE);
                }
                return;
            };
            // SAFETY: Tauri hands out the live NSWindow of this window, and
            // we are on the main thread as AppKit requires.
            let ns_window: &NSWindow = unsafe { &*(raw as *const NSWindow) };
            let alert = NSAlert::new(mtm);
            build(&alert);
            let once = Cell::new(done);
            let handler = RcBlock::new(move |response: isize| {
                if let Some(done) = once.take() {
                    done(response);
                }
            });
            alert.beginSheetModalForWindow_completionHandler(ns_window, Some(&handler));
        })
        .is_ok()
}

#[cfg(target_os = "macos")]
pub fn show<R: Runtime>(window: &WebviewWindow<R>, text: &'static str) {
    use objc2_foundation::NSString;
    sheet(
        window,
        move |alert| {
            alert.setMessageText(&NSString::from_str(HEADING));
            alert.setInformativeText(&NSString::from_str(text));
        },
        None,
    );
}

/// Asks once whether to end anyway. `then` gets true for the Anyway button
/// and false for Cancel. Cancel is first, so Return and Escape keep the
/// text. If the window is already gone there is nothing left to keep.
#[cfg(target_os = "macos")]
pub fn ask_unsaved<R: Runtime>(
    window: &WebviewWindow<R>,
    ending: Ending,
    then: impl FnOnce(bool) + Send + 'static,
) {
    use objc2_app_kit::NSAlertSecondButtonReturn;
    use objc2_foundation::NSString;
    use std::sync::{Arc, Mutex};

    let then = Arc::new(Mutex::new(Some(then)));
    let answer = then.clone();
    let asked = sheet(
        window,
        move |alert| {
            alert.setMessageText(&NSString::from_str(UNSAVED));
            alert.setInformativeText(&NSString::from_str(ending.detail()));
            alert.addButtonWithTitle(&NSString::from_str("Cancel"));
            alert.addButtonWithTitle(&NSString::from_str(ending.button()));
        },
        Some(Box::new(move |response| {
            if let Some(then) = answer.lock().unwrap_or_else(|e| e.into_inner()).take() {
                then(response == GONE || response == NSAlertSecondButtonReturn);
            }
        })),
    );
    if !asked {
        if let Some(then) = then.lock().unwrap_or_else(|e| e.into_inner()).take() {
            then(true);
        }
    }
}

#[cfg(not(target_os = "macos"))]
pub fn show<R: Runtime>(_window: &WebviewWindow<R>, text: &'static str) {
    eprintln!("togo-preview: {HEADING}. {text}");
}

// No native sheet here yet: say so and keep the text by cancelling.
#[cfg(not(target_os = "macos"))]
pub fn ask_unsaved<R: Runtime>(
    _window: &WebviewWindow<R>,
    ending: Ending,
    then: impl FnOnce(bool) + Send + 'static,
) {
    eprintln!("togo-preview: {UNSAVED} {}", ending.detail());
    let _ = ending.button();
    then(false);
}
