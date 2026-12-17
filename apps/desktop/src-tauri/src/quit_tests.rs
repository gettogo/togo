//! Text typed just before a quit is there after the next start, in three
//! links: the window saves it on togo:closing and holds togoSaving until
//! the reply (src/shell.test.ts); this wait follows that flag; and the
//! library commits a draft before replying and keeps it across a reopen
//! (its one_draft_wins_offline_and_a_clear_keeps_its_revision_after_reopen).

use crate::acl_tests::app;
use crate::closing::{settle, Page, WAIT};
use std::{
    sync::atomic::{AtomicU32, Ordering},
    time::{Duration, Instant},
};

/// A page that reports a save in flight for its first answers.
struct Saving(AtomicU32);

impl Page for Saving {
    fn announce(&self) -> bool {
        true
    }
    fn ask(&self, reply: Box<dyn Fn(bool) + Send>) -> bool {
        let left = self.0.load(Ordering::SeqCst);
        self.0.store(left.saturating_sub(1), Ordering::SeqCst);
        reply(left > 0);
        true
    }
}

#[test]
fn the_wait_follows_a_page_that_is_saving() {
    let page = [Saving(AtomicU32::new(3))];
    let took = settle(&page, Instant::now() + WAIT);
    assert!(
        took >= Duration::from_millis(100) && took < Duration::from_millis(600),
        "{took:?}"
    );
    // A page that never stops saving is left at the deadline.
    let stuck = [Saving(AtomicU32::new(u32::MAX))];
    let short = Duration::from_millis(300);
    let took = settle(&stuck, Instant::now() + short);
    assert!(
        took >= short && took < short + Duration::from_millis(150),
        "{took:?}"
    );
}

#[test]
fn a_page_that_never_answers_is_left_at_the_deadline() {
    let (_app, window) = app();
    // The mock page never answers, like a page that hangs while saving.
    let short = Duration::from_millis(300);
    let took = settle(std::slice::from_ref(&window), Instant::now() + short);
    assert!(
        took >= short && took < short + Duration::from_millis(150),
        "{took:?}"
    );
    assert_eq!(WAIT, Duration::from_secs(2));
}
