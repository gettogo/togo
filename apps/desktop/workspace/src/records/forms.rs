//! The request revision covers the entire form. Validate the definition
//! before caching, then check a submission in display order, without
//! applying defaults or turning typed words into option IDs.
use super::{harness, nonempty, validate::optional};
use serde::{Deserialize, Deserializer, Serialize};
use serde_json::Value;
use std::collections::BTreeSet;

pub(crate) fn value(s: &str) -> bool {
    !s.is_empty() && s.len() <= 4096 && !s.chars().any(|c| c.is_control() && c != '\t' && c != '\n')
}

fn unique(values: &[Value]) -> bool {
    let mut seen = BTreeSet::new();
    values
        .iter()
        .all(|v| v.as_str().is_some_and(|s| seen.insert(s)))
}

pub(super) fn valid(row: &Value) -> bool {
    let Some(questions) = row["form"]["questions"].as_array() else {
        return false;
    };
    let secret = questions.iter().any(|q| q["secret"] == true);
    if row.get("choices").is_some()
        || row["action"]["kind"] != "question"
        || row["action"].get("command").is_some()
        || row["responseMode"] == "message"
        || secret && row["responseMode"] != "terminal"
        || !optional(row, "outcome", |outcome| {
            row["state"] == "answered"
                && outcome["decision"] == "answered"
                && outcome.get("choiceId").is_none()
        })
    {
        return false;
    }
    valid_questions(questions, secret)
}

pub(super) fn valid_questions(questions: &[Value], secret: bool) -> bool {
    let mut seen = BTreeSet::new();
    (1..=64).contains(&questions.len())
        && questions.iter().all(|q| {
            if !harness::question(q) {
                return false;
            }
            if let Some(when) = q.get("when") {
                let Some(equals) = when["equals"].as_array() else {
                    return false;
                };
                if !when["question"]
                    .as_str()
                    .is_some_and(|id| seen.contains(id))
                    || equals.is_empty()
                    || !unique(equals)
                {
                    return false;
                }
            }
            let mut options = BTreeSet::new();
            nonempty(&q["id"]).is_some_and(|id| seen.insert(id))
                && q["options"].as_array().is_some_and(|items| {
                    items
                        .iter()
                        .all(|o| nonempty(&o["id"]).is_some_and(|id| options.insert(id)))
                })
                && (q["secret"] != true || options.is_empty())
                && optional(q, "default", |defaults| {
                    let Some(values) = defaults.as_array() else {
                        return false;
                    };
                    let mut custom = q["allowText"] == true;
                    !secret
                        && (q["multi"] == true || values.len() <= 1)
                        && unique(values)
                        && values.iter().all(|v| {
                            v.as_str().is_some_and(|s| {
                                value(s) && (options.contains(s) || std::mem::take(&mut custom))
                            })
                        })
                })
        })
}

// Unlike an omitted field, an explicit null is never valid.
pub(crate) fn present<'de, D: Deserializer<'de>, T: Deserialize<'de>>(
    d: D,
) -> Result<Option<T>, D::Error> {
    T::deserialize(d).map(Some)
}

#[derive(Deserialize, Serialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub(crate) struct Field {
    question_id: String,
    #[serde(
        default,
        deserialize_with = "present",
        skip_serializing_if = "Option::is_none"
    )]
    option_ids: Option<Vec<String>>,
    #[serde(
        default,
        deserialize_with = "present",
        skip_serializing_if = "Option::is_none"
    )]
    text: Option<String>,
}

impl Field {
    pub(crate) fn one_option(&self) -> bool {
        self.text.is_none() && matches!(self.option_ids.as_deref(), Some([_]))
    }

    fn matches(&self, q: &Value) -> bool {
        let picks = self.option_ids.as_deref().unwrap_or_default();
        if self.option_ids.is_some() && picks.is_empty()
            || self
                .text
                .as_ref()
                .is_some_and(|s| q["allowText"] != true || !value(s))
        {
            return false;
        }
        let count = picks.len() + usize::from(self.text.is_some());
        let Some(options) = q["options"].as_array() else {
            return false;
        };
        let mut offered = options.iter();
        count > 0
            && (count == 1 || q["multi"] == true)
            && picks
                .iter()
                .all(|id| value(id) && offered.any(|o| o["id"] == id.as_str()))
    }

    fn triggers(&self, when: &Value) -> bool {
        when["question"] == self.question_id
            && when["equals"].as_array().is_some_and(|values| {
                values.iter().any(|want| {
                    self.text
                        .iter()
                        .chain(self.option_ids.iter().flatten())
                        .any(|v| want == v.as_str())
                })
            })
    }
}

// Only a checked request record reaches the cache.
pub(crate) fn accepts(form: &Value, answers: &[Field]) -> bool {
    let Some(questions) = form["questions"].as_array() else {
        return false;
    };
    let mut next = 0;
    for q in questions {
        if q["secret"] == true {
            return false;
        }
        if let Some(when) = q.get("when") {
            if !answers[..next].iter().any(|field| field.triggers(when)) {
                continue;
            }
        }
        match answers.get(next) {
            Some(field) if q["id"] == field.question_id => {
                if !field.matches(q) {
                    return false;
                }
                next += 1;
            }
            _ if q["required"] == false => {}
            _ => return false,
        }
    }
    next == answers.len()
}
