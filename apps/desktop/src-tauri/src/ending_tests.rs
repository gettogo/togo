use super::*;
use std::collections::{HashMap, HashSet};

fn ms(n: u64) -> Duration {
    Duration::from_millis(n)
}

fn announced(out: &[Effect]) -> Vec<(String, u64)> {
    out.iter()
        .filter_map(|e| match e {
            Effect::Announce { window, attempt } => Some((window.clone(), *attempt)),
            _ => None,
        })
        .collect()
}

fn two() -> Machine {
    let mut m = Machine::default();
    m.opened("a");
    m.opened("b");
    m
}

#[test]
fn a_saved_close_destroys_only_that_window() {
    let t = Instant::now();
    let mut m = two();
    let out = m.close("a", t);
    let (_, n) = announced(&out)[0].clone();
    assert!(m.reply("a", n, Report::Saving, t).is_empty());
    assert_eq!(
        m.reply("a", n, Report::Saved, t),
        [Effect::Destroy("a".into())]
    );
    assert!(!m.busy());
}

#[test]
fn missing_and_wrong_answers_are_not_proof() {
    let t = Instant::now();
    let mut m = two();
    let n = announced(&m.close("a", t))[0].1;
    // An answer for another attempt, and one that cannot be read.
    assert!(m.reply("a", n + 7, Report::Saved, t).is_empty());
    assert!(m.reply("a", n, Report::Unknown, t).is_empty());
    let out = m.tick(t + WAIT);
    assert_eq!(
        out,
        [Effect::Ask {
            window: Some("a".into()),
            quit: false
        }]
    );
    // Too late: the question is up.
    assert!(m.reply("a", n, Report::Saved, t + WAIT).is_empty());
    assert_eq!(
        m.chose(false),
        [Effect::GiveBack {
            window: "a".into(),
            attempt: n
        }]
    );
    assert!(!m.busy());
}

#[test]
fn a_quit_takes_over_a_close_without_a_second_announcement() {
    let t = Instant::now();
    let mut m = two();
    let first = announced(&m.close("a", t));
    let out = m.quit(false, t + ms(500));
    // Only b is announced; a keeps its attempt.
    assert_eq!(
        announced(&out)
            .iter()
            .map(|(w, _)| w.as_str())
            .collect::<Vec<_>>(),
        ["b"]
    );
    assert!(!m.may_open());
    let b = announced(&out)[0].1;
    assert!(m.reply("a", first[0].1, Report::Saved, t).is_empty());
    assert_eq!(m.reply("b", b, Report::Saved, t), [Effect::EndApp]);
}

#[test]
fn cancel_gives_editing_back_and_ignores_late_answers() {
    let t = Instant::now();
    let mut m = two();
    let out = m.quit(false, t);
    let a = announced(&out)[0].1;
    m.tick(t + WAIT);
    let back = m.chose(false);
    assert!(back.contains(&Effect::QuitCancelled));
    assert!(m.may_open());
    assert!(m.reply("a", a, Report::Saved, t + WAIT).is_empty());
    // A new close gets a new number.
    let again = announced(&m.close("a", t + WAIT));
    assert!(again[0].1 > a);
}

#[test]
fn a_logout_ends_after_the_wait_but_not_before() {
    let t = Instant::now();
    let mut m = two();
    m.quit(true, t);
    assert!(m.tick(t + ms(1999)).is_empty());
    let out = m.tick(t + WAIT);
    assert!(matches!(out[0], Effect::Log(_)));
    assert_eq!(out[1], Effect::EndApp);
}

#[test]
fn a_logout_during_a_question_still_waits() {
    let t = Instant::now();
    let mut m = two();
    m.close("a", t);
    m.tick(t + WAIT);
    let later = t + ms(5000);
    m.quit(true, later);
    assert!(m.chose(true).is_empty());
    assert!(m.tick(later + ms(1999)).is_empty());
    assert_eq!(m.tick(later + WAIT).last(), Some(&Effect::EndApp));
}

// A tiny generator, so every run checks the same sequences.
struct Rng(u64);
impl Rng {
    fn next(&mut self) -> u64 {
        self.0 ^= self.0 << 13;
        self.0 ^= self.0 >> 7;
        self.0 ^= self.0 << 17;
        self.0
    }
    fn below(&mut self, n: u64) -> u64 {
        self.next() % n
    }
}

/// What the test knows, apart from the machine.
#[derive(Default)]
struct World {
    open: HashSet<String>,
    // The attempt each window was last announced with in this ending.
    attempts: HashMap<String, u64>,
    // Windows whose page said saved for exactly that attempt.
    proven: HashSet<String>,
    // When a logout was asked for in this ending.
    logout: Option<Instant>,
}

impl World {
    fn check(&mut self, m: &Machine, out: &[Effect], now: Instant, chose_anyway: bool) -> bool {
        for e in out {
            match e {
                Effect::Announce { window, attempt } => {
                    assert!(
                        !self.attempts.contains_key(window),
                        "{window} announced twice"
                    );
                    self.attempts.insert(window.clone(), *attempt);
                }
                Effect::Destroy(w) => {
                    assert!(
                        chose_anyway || self.proven.contains(w),
                        "{w} closed unsaved"
                    );
                    self.open.remove(w);
                }
                Effect::EndApp => {
                    let logout = self.logout.is_some_and(|t| now >= t + WAIT);
                    let saved = self.open.iter().all(|w| self.proven.contains(w));
                    assert!(chose_anyway || logout || saved, "ended unsaved");
                    return true;
                }
                _ => {}
            }
        }
        if !m.busy() {
            self.attempts.clear();
            self.proven.clear();
            self.logout = None;
        }
        false
    }
}

#[test]
fn the_app_never_ends_over_a_draft_not_proven_saved() {
    let names = ["w0", "w1", "w2", "w3"];
    for seed in 1..=3000u64 {
        let mut rng = Rng(seed.wrapping_mul(0x9E37_79B9_7F4A_7C15) | 1);
        let mut m = Machine::default();
        let mut world = World::default();
        let mut now = Instant::now();
        for _ in 0..60 {
            let w = names[rng.below(4) as usize].to_owned();
            let mut anyway = false;
            let out = match rng.below(9) {
                0 => {
                    if m.may_open() && world.open.insert(w.clone()) {
                        m.opened(&w);
                    }
                    Vec::new()
                }
                1 => m.close(&w, now),
                2 => {
                    let system = rng.below(4) == 0;
                    if system && world.logout.is_none() {
                        world.logout = Some(now);
                    }
                    m.quit(system, now)
                }
                3 | 4 => {
                    let current = world.attempts.get(&w).copied().unwrap_or(0);
                    let attempt = match rng.below(3) {
                        0 => current,
                        1 => current.saturating_sub(1),
                        _ => rng.below(50),
                    };
                    let report = [
                        Report::Saving,
                        Report::Saved,
                        Report::Unsaved,
                        Report::Unknown,
                    ][rng.below(4) as usize];
                    if report == Report::Saved
                        && attempt == current
                        && current != 0
                        && m.waiting().contains(&(w.clone(), attempt))
                    {
                        world.proven.insert(w.clone());
                    }
                    m.reply(&w, attempt, report, now)
                }
                5 => {
                    world.open.remove(&w);
                    world.proven.remove(&w);
                    m.gone(&w, now)
                }
                6 | 7 => {
                    now += ms(rng.below(900));
                    m.tick(now)
                }
                _ => {
                    anyway = rng.below(2) == 0;
                    m.chose(anyway)
                }
            };
            if world.check(&m, &out, now, anyway) {
                break;
            }
        }
    }
}
