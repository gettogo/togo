//! A plain native message when the launch context is unusable. The window
//! behind it keeps its connecting state; nothing falls back to another home.

use tauri::{Runtime, WebviewWindow};

const HEADING: &str = "Togo Preview cannot reach its helper";

#[cfg(target_os = "macos")]
pub fn show<R: Runtime>(window: &WebviewWindow<R>, text: &'static str) {
    use objc2::MainThreadMarker;
    use objc2_app_kit::{NSAlert, NSWindow};
    use objc2_foundation::NSString;

    let target = window.clone();
    let _ = window.run_on_main_thread(move || {
        let (Some(mtm), Ok(raw)) = (MainThreadMarker::new(), target.ns_window()) else {
            return;
        };
        // SAFETY: Tauri hands out the live NSWindow of this window, and we
        // are on the main thread as AppKit requires.
        let ns_window: &NSWindow = unsafe { &*(raw as *const NSWindow) };
        let alert = NSAlert::new(mtm);
        alert.setMessageText(&NSString::from_str(HEADING));
        alert.setInformativeText(&NSString::from_str(text));
        alert.beginSheetModalForWindow_completionHandler(ns_window, None);
    });
}

#[cfg(not(target_os = "macos"))]
pub fn show<R: Runtime>(_window: &WebviewWindow<R>, text: &'static str) {
    eprintln!("togo-preview: {HEADING}. {text}");
}
