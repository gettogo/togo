//! Closing a window or quitting, as plain state with no Tauri in it.
//!
//! One ending at a time for the whole app. Each window in it gets a
//! numbered attempt; its page answers with that number, and any other
//! number is ignored, also late answers after Cancel. Only an explicit
//! "saved" for the current attempt proves a window saved; anything else is
//! not known and counts as unsaved when the time is up. Then the person is
//! asked once, and without an answer nothing ends. The single exception is
//! the system ending the session, which ends after the wait.

use std::{
    collections::BTreeMap,
    time::{Duration, Instant},
};

pub const WAIT: Duration = Duration::from_secs(2);

/// What a page says about its drafts for one attempt.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Report {
    Saving,
    Saved,
    Unsaved,
    /// No answer for this attempt, or one that cannot be read.
    Unknown,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Effect {
    /// Tell the page it is closing, with the attempt's number.
    Announce {
        window: String,
        attempt: u64,
    },
    /// Ask the person, on this window if it is still there, else app-wide.
    Ask {
        window: Option<String>,
        quit: bool,
    },
    /// Closing was called off: editing returns for this attempt.
    GiveBack {
        window: String,
        attempt: u64,
    },
    Destroy(String),
    EndApp,
    /// A quit was called off.
    QuitCancelled,
    /// A line for stderr. It never holds draft text.
    Log(String),
}

#[derive(Clone, Copy, PartialEq, Eq, Debug)]
enum Kind {
    Close,
    Quit { system: bool },
}

#[derive(Clone, Copy, PartialEq, Eq, Debug)]
enum Phase {
    Waiting,
    Asking,
}

struct Ending {
    kind: Kind,
    phase: Phase,
    deadline: Instant,
    /// Window, its attempt and what is known about it.
    windows: BTreeMap<String, (u64, Option<bool>)>,
}

#[derive(Default)]
pub struct Machine {
    open: Vec<String>,
    next: u64,
    ending: Option<Ending>,
}

impl Machine {
    pub fn opened(&mut self, window: &str) {
        if !self.open.iter().any(|w| w == window) {
            self.open.push(window.to_owned());
        }
    }

    /// No new windows while a quit is under way.
    pub fn may_open(&self) -> bool {
        !matches!(&self.ending, Some(e) if matches!(e.kind, Kind::Quit { .. }))
    }

    /// The windows waited on and the attempt each was announced with.
    pub fn waiting(&self) -> Vec<(String, u64)> {
        match &self.ending {
            Some(e) if e.phase == Phase::Waiting => e
                .windows
                .iter()
                .filter(|(_, (_, known))| known.is_none())
                .map(|(w, (a, _))| (w.clone(), *a))
                .collect(),
            _ => Vec::new(),
        }
    }

    pub fn busy(&self) -> bool {
        self.ending.is_some()
    }

    fn attempt(&mut self, window: &str, out: &mut Vec<Effect>) -> (u64, Option<bool>) {
        self.next += 1;
        out.push(Effect::Announce {
            window: window.to_owned(),
            attempt: self.next,
        });
        (self.next, None)
    }

    /// The person closes a window. Ignored while another ending runs.
    pub fn close(&mut self, window: &str, now: Instant) -> Vec<Effect> {
        let mut out = Vec::new();
        if self.ending.is_some() || !self.open.iter().any(|w| w == window) {
            return out;
        }
        let state = self.attempt(window, &mut out);
        self.ending = Some(Ending {
            kind: Kind::Close,
            phase: Phase::Waiting,
            deadline: now + WAIT,
            windows: BTreeMap::from([(window.to_owned(), state)]),
        });
        out
    }

    /// The person or the system quits. A quit takes over a close that is
    /// waiting, keeping that window's attempt.
    pub fn quit(&mut self, system: bool, now: Instant) -> Vec<Effect> {
        let mut out = Vec::new();
        let mut windows = BTreeMap::new();
        match self.ending.take() {
            Some(mut e) if e.phase == Phase::Waiting || system => {
                // A session ending while a person is asked still gets its
                // own wait; the question's answer no longer counts.
                e.phase = Phase::Waiting;
                let system = system || matches!(e.kind, Kind::Quit { system: true });
                e.kind = Kind::Quit { system };
                e.deadline = e.deadline.max(now + WAIT);
                windows = std::mem::take(&mut e.windows);
                self.ending = Some(e);
            }
            Some(e) => {
                // A person is answering a question; they answer it first.
                self.ending = Some(e);
                return out;
            }
            None => {
                self.ending = Some(Ending {
                    kind: Kind::Quit { system },
                    phase: Phase::Waiting,
                    deadline: now + WAIT,
                    windows: BTreeMap::new(),
                });
            }
        }
        for window in self.open.clone() {
            if let std::collections::btree_map::Entry::Vacant(slot) = windows.entry(window) {
                let state = self.attempt(slot.key(), &mut out);
                slot.insert(state);
            }
        }
        if let Some(e) = &mut self.ending {
            e.windows = windows;
        }
        self.decide(now, &mut out);
        out
    }

    /// A page's answer. Only the current attempt of a waited window counts.
    pub fn reply(
        &mut self,
        window: &str,
        attempt: u64,
        report: Report,
        now: Instant,
    ) -> Vec<Effect> {
        let mut out = Vec::new();
        let Some(e) = &mut self.ending else {
            return out;
        };
        if e.phase != Phase::Waiting {
            return out;
        }
        if let Some((current, known)) = e.windows.get_mut(window) {
            if *current == attempt && known.is_none() {
                match report {
                    Report::Saved => *known = Some(true),
                    Report::Unsaved => *known = Some(false),
                    Report::Saving | Report::Unknown => {}
                }
            }
        }
        self.decide(now, &mut out);
        out
    }

    /// A window is gone; it has nothing left that could be saved.
    pub fn gone(&mut self, window: &str, now: Instant) -> Vec<Effect> {
        let mut out = Vec::new();
        self.open.retain(|w| w != window);
        if let Some(e) = &mut self.ending {
            e.windows.remove(window);
        }
        self.decide(now, &mut out);
        out
    }

    pub fn tick(&mut self, now: Instant) -> Vec<Effect> {
        let mut out = Vec::new();
        self.decide(now, &mut out);
        out
    }

    /// The person's answer to the question: end anyway, or keep editing.
    pub fn chose(&mut self, anyway: bool) -> Vec<Effect> {
        let mut out = Vec::new();
        let Some(e) = self.ending.take_if(|e| e.phase == Phase::Asking) else {
            return out;
        };
        if anyway {
            finish(&e, &mut out);
        } else {
            for (window, (attempt, _)) in &e.windows {
                out.push(Effect::GiveBack {
                    window: window.clone(),
                    attempt: *attempt,
                });
            }
            if matches!(e.kind, Kind::Quit { .. }) {
                out.push(Effect::QuitCancelled);
            }
        }
        out
    }

    fn decide(&mut self, now: Instant, out: &mut Vec<Effect>) {
        let Some(e) = &mut self.ending else { return };
        if e.phase != Phase::Waiting {
            return;
        }
        let all_known = e.windows.values().all(|(_, k)| k.is_some());
        let all_saved = e.windows.values().all(|(_, k)| *k == Some(true));
        if all_saved {
            let e = self.ending.take().expect("ending");
            return finish(&e, out);
        }
        if !all_known && now < e.deadline {
            return;
        }
        if e.kind == (Kind::Quit { system: true }) {
            if now < e.deadline {
                return;
            }
            let e = self.ending.take().expect("ending");
            out.push(Effect::Log(lost(&e)));
            out.push(Effect::EndApp);
            return;
        }
        e.phase = Phase::Asking;
        let first = e
            .windows
            .iter()
            .find(|(_, (_, k))| *k != Some(true))
            .map(|(w, _)| w.clone());
        out.push(Effect::Ask {
            window: first,
            quit: matches!(e.kind, Kind::Quit { .. }),
        });
    }
}

fn finish(e: &Ending, out: &mut Vec<Effect>) {
    match e.kind {
        Kind::Close => out.extend(e.windows.keys().cloned().map(Effect::Destroy)),
        Kind::Quit { .. } => out.push(Effect::EndApp),
    }
}

fn lost(e: &Ending) -> String {
    let count = e.windows.values().filter(|(_, k)| *k != Some(true)).count();
    format!("togo-preview: the session ended with {count} window(s) whose drafts were not known to be saved")
}

#[cfg(test)]
#[path = "ending_tests.rs"]
mod tests;
