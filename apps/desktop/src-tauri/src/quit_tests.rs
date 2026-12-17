//! Text typed just before a quit is there after the next start, in three
//! links: the window saves it on togo:closing and holds togoSaving until
//! every draft is acknowledged (src/shell.test.ts); this wait follows that
//! flag and reports what togoUnsaved names; and the library commits a
//! draft before replying and keeps it across a reopen (its
//! one_draft_wins_offline_and_a_clear_keeps_its_revision_after_reopen).

use crate::acl_tests::app;
use crate::closing::{settle, Answer, Page, WAIT};
use std::{
    sync::atomic::{AtomicU32, Ordering},
    time::{Duration, Instant},
};

/// A page that is saving for its first answers, then gives `last`.
struct Fake {
    saving: AtomicU32,
    last: Answer,
    here: bool,
}

fn page(saving: u32, last: Answer) -> Fake {
    Fake {
        saving: AtomicU32::new(saving),
        last,
        here: true,
    }
}

impl Page for Fake {
    fn announce(&self) -> bool {
        self.here
    }
    fn ask(&self, reply: Box<dyn Fn(Answer) + Send>) -> bool {
        if !self.here {
            return false;
        }
        let left = self.saving.load(Ordering::SeqCst);
        self.saving.store(left.saturating_sub(1), Ordering::SeqCst);
        reply(if left > 0 { Answer::Saving } else { self.last });
        true
    }
}

const SOON: Duration = Duration::from_millis(600);

struct Timed {
    unsaved: Vec<usize>,
    took: Duration,
}

fn timed<P: Page>(pages: &[P], deadline: Instant) -> Timed {
    let start = Instant::now();
    let unsaved = settle(pages, deadline).unsaved;
    Timed {
        unsaved,
        took: start.elapsed(),
    }
}

#[test]
fn the_wait_ends_when_every_draft_is_saved() {
    let settled = timed(&[page(3, Answer::Saved)], Instant::now() + WAIT);
    assert!(settled.unsaved.is_empty());
    assert!(
        settled.took >= Duration::from_millis(100) && settled.took < SOON,
        "{:?}",
        settled.took
    );
}

#[test]
fn an_unsaved_draft_is_reported_as_soon_as_the_page_says_so() {
    let settled = timed(&[page(2, Answer::Unsaved)], Instant::now() + WAIT);
    assert_eq!(settled.unsaved, [0]);
    assert!(settled.took < SOON, "{:?}", settled.took);
}

#[test]
fn still_saving_at_the_deadline_counts_as_unsaved() {
    let short = Duration::from_millis(300);
    let settled = timed(&[page(u32::MAX, Answer::Saved)], Instant::now() + short);
    assert_eq!(settled.unsaved, [0]);
    assert!(
        settled.took >= short && settled.took < short + Duration::from_millis(150),
        "{:?}",
        settled.took
    );
}

#[test]
fn of_two_windows_only_the_unsaved_one_is_named() {
    let pages = [page(1, Answer::Saved), page(4, Answer::Unsaved)];
    assert_eq!(settle(&pages, Instant::now() + WAIT).unsaved, [1]);
}

#[test]
fn a_window_already_gone_has_nothing_left_to_save() {
    let mut gone = page(0, Answer::Unsaved);
    gone.here = false;
    let settled = timed(&[gone], Instant::now() + WAIT);
    assert!(settled.unsaved.is_empty());
    assert!(settled.took < Duration::from_millis(50));
}

#[test]
fn a_page_that_never_answers_is_unsaved_at_the_deadline() {
    let (_app, window) = app();
    // The mock page never answers, like a page that hangs while saving.
    let short = Duration::from_millis(300);
    let settled = timed(std::slice::from_ref(&window), Instant::now() + short);
    assert_eq!(settled.unsaved, [0]);
    assert!(
        settled.took >= short && settled.took < short + Duration::from_millis(150),
        "{:?}",
        settled.took
    );
    assert_eq!(WAIT, Duration::from_secs(2));
}

#[test]
fn answers_are_read_from_the_page_result() {
    assert_eq!(Answer::parse("\"saved\""), Answer::Saved);
    assert_eq!(Answer::parse("\"unsaved\""), Answer::Unsaved);
    assert_eq!(Answer::parse("\"saving\""), Answer::Saving);
    // Anything unexpected keeps the wait going until the deadline.
    assert_eq!(Answer::parse("null"), Answer::Saving);
}
