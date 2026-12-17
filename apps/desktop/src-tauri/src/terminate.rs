//! A quit from the Dock, an Apple event or logout goes straight to
//! applicationWillTerminate in the event loop, with no chance to save
//! drafts. Answering applicationShouldTerminate with "later" gives the
//! same two second wait as the menu's Quit, then lets AppKit finish or
//! cancel the quit. A logout, restart or shutdown is never held up.

use objc2::{
    ffi, msg_send,
    rc::Retained,
    runtime::{AnyClass, AnyObject, Imp, Sel},
    sel, MainThreadMarker,
};
use objc2_app_kit::NSApplication;
use objc2_foundation::{NSAppleEventDescriptor, NSAppleEventManager};
use std::sync::OnceLock;

// The delegate class the event loop installs.
const DELEGATE: &std::ffi::CStr = c"TaoAppDelegateParent";
// NSApplicationTerminateReply values.
const CANCEL: usize = 0;
const NOW: usize = 1;
const LATER: usize = 2;
// keyAEQuitReason: the system sets it on the quit event for a logout,
// restart or shutdown, and leaves it out when a person quits the app.
const QUIT_REASON: u32 = u32::from_be_bytes(*b"why?");

type Hook = Box<dyn Fn(bool) -> bool + Send + Sync>;
static HOOK: OnceLock<Hook> = OnceLock::new();

fn for_the_system() -> bool {
    let manager = NSAppleEventManager::sharedAppleEventManager();
    let Some(event) = manager.currentAppleEvent() else {
        return false;
    };
    // SAFETY: attributeDescriptorForKeyword: takes an AEKeyword and returns
    // a descriptor or nil.
    let reason: Option<Retained<NSAppleEventDescriptor>> =
        unsafe { msg_send![&*event, attributeDescriptorForKeyword: QUIT_REASON] };
    reason.is_some()
}

extern "C-unwind" fn should_terminate(_: *mut AnyObject, _: Sel, _: *mut AnyObject) -> usize {
    match HOOK.get() {
        // The hook starts the wait; false means a quit is already under way.
        Some(hook) => {
            if hook(for_the_system()) {
                LATER
            } else {
                CANCEL
            }
        }
        None => NOW,
    }
}

/// Installs the hook once. It runs on the main thread, gets whether the
/// system is ending the session, and must return quickly; it returns
/// false if a quit is already in progress.
pub fn install(hook: impl Fn(bool) -> bool + Send + Sync + 'static) {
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

/// Answers the quit AppKit asked about: go on, or stay. Main thread only.
pub fn finish(go: bool) {
    if let Some(mtm) = MainThreadMarker::new() {
        NSApplication::sharedApplication(mtm).replyToApplicationShouldTerminate(go);
    }
}
