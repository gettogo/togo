//! A quit from the Dock, an Apple event or logout goes straight to
//! applicationWillTerminate in the event loop, with no chance to save
//! drafts. Answering applicationShouldTerminate with "later" gives the
//! same two second wait as the menu's Quit, then lets AppKit finish the
//! quit as usual, so a logout is never cancelled by us.

use objc2::{
    ffi,
    runtime::{AnyClass, AnyObject, Imp, Sel},
    sel, MainThreadMarker,
};
use objc2_app_kit::NSApplication;
use std::sync::OnceLock;

// The delegate class the event loop installs.
const DELEGATE: &std::ffi::CStr = c"TaoAppDelegateParent";
// NSApplicationTerminateReply values.
const CANCEL: usize = 0;
const NOW: usize = 1;
const LATER: usize = 2;

type Hook = Box<dyn Fn() -> bool + Send + Sync>;
static HOOK: OnceLock<Hook> = OnceLock::new();

extern "C-unwind" fn should_terminate(_: *mut AnyObject, _: Sel, _: *mut AnyObject) -> usize {
    match HOOK.get() {
        // The hook starts the wait; false means a quit is already under way.
        Some(hook) => {
            if hook() {
                LATER
            } else {
                CANCEL
            }
        }
        None => NOW,
    }
}

/// Installs the hook once. It runs on the main thread and must return
/// quickly; it returns false if a quit is already in progress.
pub fn install(hook: impl Fn() -> bool + Send + Sync + 'static) {
    if HOOK.set(Box::new(hook)).is_err() {
        return;
    }
    let Some(class) = AnyClass::get(DELEGATE) else {
        return;
    };
    // SAFETY: the function matches the selector's signature, an unsigned
    // reply from one object argument, as the type string says.
    unsafe {
        let imp: Imp = std::mem::transmute::<
            extern "C-unwind" fn(*mut AnyObject, Sel, *mut AnyObject) -> usize,
            Imp,
        >(should_terminate);
        ffi::class_addMethod(
            class as *const AnyClass as *mut AnyClass,
            sel!(applicationShouldTerminate:),
            imp,
            c"Q@:@".as_ptr(),
        );
    }
}

/// Lets AppKit finish the quit it asked about. Main thread only.
pub fn finish() {
    if let Some(mtm) = MainThreadMarker::new() {
        NSApplication::sharedApplication(mtm).replyToApplicationShouldTerminate(true);
    }
}
