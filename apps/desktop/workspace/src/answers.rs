//! The page can answer a live request. The native copy supplies the
//! target, and only the current helper connection can write the answer.
use crate::{
    error, follow,
    records::{self, forms, Key},
    reply,
    wire::{Connection, Error},
    Core, Workspace,
};
use serde::Deserialize;
use serde_json::{json, Value};
use std::{
    sync::{
        atomic::{AtomicBool, Ordering},
        mpsc::{self, Receiver, SyncSender},
        Arc, Mutex, Weak,
    },
    time::{Duration, Instant},
};
use uuid::Uuid;

const QUEUE_LIMIT: Duration = Duration::from_secs(5);

#[derive(Deserialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub(super) struct Ask {
    pub stream: String,
    pub request_id: String,
    pub request_rev: String,
    #[serde(default, deserialize_with = "forms::present")]
    pub choice_id: Option<String>,
    #[serde(default, deserialize_with = "forms::present")]
    text: Option<String>,
    #[serde(default, deserialize_with = "forms::present")]
    answers: Option<Vec<forms::Field>>,
}

impl Ask {
    // Older helpers advertised text and optional answers on OMP questions.
    // Once offered() has checked the IDs, its key driver needs one fixed pick.
    fn one_fixed_pick(&self, request: &Value) -> bool {
        match self.answers.as_deref() {
            None => self.choice_id.is_some() && self.text.is_none(),
            Some([field]) => {
                field.one_option()
                    && request["form"]["questions"]
                        .as_array()
                        .is_some_and(|questions| match questions.as_slice() {
                            [q] => {
                                q["multi"] == false
                                    && q.get("when").is_none()
                                    && q["options"]
                                        .as_array()
                                        .is_some_and(|options| options.len() >= 2)
                            }
                            _ => false,
                        })
            }
            _ => false,
        }
    }

    fn offered(&self, request: &Value, negotiated: bool) -> bool {
        // The helper rechecks the same boundary. Never infer a refusal
        // from an option's spelling, position or translated label.
        let action = &request["action"];
        let text = action.get("command").unwrap_or(&action["target"]);
        // The agent withdrew a fully hidden target from every device.
        if action["redacted"] == true && text == "[redacted]" {
            return false;
        }
        let deny_only =
            action["source"] == "missing" || action["omittedBytes"].as_u64().is_some_and(|n| n > 0);
        match (
            self.choice_id.as_ref(),
            self.answers.as_deref(),
            request.get("form"),
        ) {
            (None, Some(fields), Some(form)) => {
                !deny_only && negotiated && self.text.is_none() && forms::accepts(form, fields)
            }
            (Some(id), None, None) => {
                self.text
                    .as_ref()
                    .is_none_or(|s| request["action"]["kind"] == "question" && forms::value(s))
                    && request["choices"].as_array().is_some_and(|choices| {
                        choices.iter().any(|choice| {
                            choice["id"] == id.as_str()
                                && (!deny_only || choice["role"] == "deny" && self.text.is_none())
                                && (choice["acceptsText"] == true) == self.text.is_some()
                        })
                    })
            }
            _ => false,
        }
    }
}

#[derive(PartialEq)]
struct Target {
    conversation: String,
    generation: String,
    run: String,
}

pub(super) struct Command {
    ask: Ask,
    target: Target,
    id: String,
}

impl Command {
    pub(super) fn params(&self) -> Value {
        let mut params = json!({
            "op":"answer", "commandId":self.id,
            "conversationId":self.target.conversation, "generation":self.target.generation,
            "runId":self.target.run, "requestId":self.ask.request_id,
            "requestRev":self.ask.request_rev,
        });
        if let Some(fields) = &self.ask.answers {
            params["answers"] = json!(fields);
        } else {
            params["choiceId"] = json!(self.ask.choice_id);
            if let Some(text) = &self.ask.text {
                params["text"] = json!(text);
            }
        }
        params
    }

    fn receipt(&self, raw: Value) -> Result<Value, Error> {
        let (_, row) = records::decode(raw);
        if row["kind"] != "receipt" || row["id"] != self.id {
            return Err(Error::Invalid);
        }
        for (field, expected) in [
            ("requestId", &self.ask.request_id),
            ("conversationId", &self.target.conversation),
            ("generation", &self.target.generation),
            ("runId", &self.target.run),
        ] {
            if row
                .get(field)
                .is_some_and(|value| value != expected.as_str())
            {
                return Err(Error::Invalid);
            }
        }
        Ok(row)
    }
}

impl Core {
    fn check_stream(&self, window: &str, ask: &Ask) -> Result<(), &'static str> {
        if self
            .windows
            .get(window)
            .is_some_and(|s| s.id == ask.stream && s.active() && !s.stopped)
        {
            Ok(())
        } else {
            Err("stale")
        }
    }

    fn answer_target(&self, ask: &Ask) -> Result<Target, &'static str> {
        if self.phase != "following" {
            return Err("offline");
        }
        let row = |kind: &str, id: &str| {
            self.cache
                .rows
                .get(&Key {
                    kind: kind.into(),
                    id: id.into(),
                })
                .filter(|v| v["kind"] == kind)
                .ok_or("closed")
        };
        let q = row("request", &ask.request_id)?;
        if q["state"] != "open"
            || q["rev"] != ask.request_rev
            || q["responseMode"] != "live"
            || !ask.offered(q, self.cache.forms)
        {
            return Err("closed");
        }
        let conversation = q["conversationId"].as_str().ok_or("closed")?;
        let c = row("conversation", conversation)?;
        if c["agent"] == "omp" && q["action"]["kind"] == "question" && !ask.one_fixed_pick(q) {
            return Err("closed");
        }
        if c["generation"] != q["generation"]
            || c.get("activeRunId").is_some_and(|id| id != &q["runId"])
            || !c["actions"]
                .as_array()
                .is_some_and(|actions| actions.iter().any(|a| a == "answer"))
        {
            return Err("closed");
        }
        Ok(Target {
            conversation: conversation.into(),
            generation: q["generation"].as_str().ok_or("closed")?.into(),
            run: q["runId"].as_str().ok_or("closed")?.into(),
        })
    }
}

pub(super) struct Job {
    command: Command,
    generation: u64,
    window: String,
    until: Instant,
    claimed: Arc<AtomicBool>,
    result: SyncSender<Value>,
}

pub(super) struct Pending {
    work: Workspace,
    request: String,
    stream: String,
    claimed: Arc<AtomicBool>,
    result: Receiver<Value>,
}

impl Workspace {
    pub(super) fn queue_answer(
        &self,
        window: &str,
        ask: Ask,
        focused: bool,
    ) -> Result<Pending, Value> {
        let mut core = self.lock();
        core.check_stream(window, &ask)
            .map_err(|why| error(&ask.stream, why))?;
        if !focused {
            return Err(error(&ask.stream, "inactive"));
        }
        let target = core
            .answer_target(&ask)
            .map_err(|why| error(&ask.stream, why))?;
        if core.answering.contains(&ask.request_id) {
            return Err(error(&ask.stream, "busy"));
        }
        let (result, rx) = mpsc::sync_channel(1);
        let claimed = Arc::new(AtomicBool::new(false));
        let request = ask.request_id.clone();
        let stream = ask.stream.clone();
        let job = Job {
            command: Command {
                ask,
                target,
                id: Uuid::new_v4().to_string(),
            },
            generation: core.generation,
            window: window.into(),
            until: Instant::now() + QUEUE_LIMIT,
            claimed: claimed.clone(),
            result,
        };
        self.jobs
            .try_send(crate::Job::Answer(job))
            .map_err(|e| match e {
                mpsc::TrySendError::Full(_) => error(&stream, "busy"),
                mpsc::TrySendError::Disconnected(_) => error(&stream, "offline"),
            })?;
        core.answering.insert(request.clone());
        Ok(Pending {
            work: self.clone(),
            request,
            stream,
            claimed,
            result: rx,
        })
    }
}

impl Pending {
    pub(super) fn wait(self) -> Value {
        // A queued answer must not be sent after the page was told it
        // stayed local. Once claimed, the socket's own deadline applies.
        match self.result.recv_timeout(QUEUE_LIMIT) {
            Ok(value) => value,
            Err(_) if self.claimed.swap(true, Ordering::AcqRel) => self
                .result
                .recv()
                .unwrap_or_else(|_| error(&self.stream, "unknown")),
            Err(_) => error(&self.stream, "offline"),
        }
    }
}

impl Drop for Pending {
    fn drop(&mut self) {
        self.claimed.store(true, Ordering::Release);
        self.work.lock().answering.remove(&self.request);
    }
}

impl Job {
    fn claim(&self, core: &Core) -> Result<(), &'static str> {
        if core.generation != self.generation || Instant::now() >= self.until {
            return Err("offline");
        }
        core.check_stream(&self.window, &self.command.ask)?;
        if core.answer_target(&self.command.ask)? != self.command.target {
            return Err("closed");
        }
        if self.claimed.swap(true, Ordering::AcqRel) {
            return Err("offline");
        }
        Ok(())
    }
}

pub(super) fn serve(
    socket: &mut Connection,
    shared: &Weak<Mutex<Core>>,
    job: Job,
) -> Result<(), Error> {
    let state = shared.upgrade().ok_or(Error::Offline)?;
    let id = &job.command.ask.stream;
    let claim = {
        let core = state.lock().map_err(|_| Error::Offline)?;
        job.claim(&core)
    };
    if let Err(why) = claim {
        let _ = job.result.send(error(id, why));
        return Ok(());
    }
    let mut sent = false;
    let result = socket
        .answer(&job.command, &mut sent)
        .and_then(|raw| job.command.receipt(raw));
    follow::drain(socket, shared)?;
    match result {
        Ok(receipt) => {
            let _ = job.result.send(reply(id, json!({"receipt":receipt})));
            Ok(())
        }
        Err(e) => {
            let why = match e {
                Error::Unsupported => "unsupported",
                _ if sent => "unknown",
                _ => "offline",
            };
            let _ = job.result.send(error(id, why));
            match e {
                Error::Busy | Error::Stale => Ok(()),
                _ => Err(e),
            }
        }
    }
}

#[cfg(test)]
mod inspection_tests {
    use super::*;

    #[test]
    fn only_a_declared_denial_can_answer_an_incomplete_permission() {
        let pick = |id: &str| {
            serde_json::from_value::<Ask>(json!({
                "stream":"s", "requestId":"q", "requestRev":"r", "choiceId":id
            }))
            .unwrap()
        };
        let mut row = json!({"choices":[
            {"id":"deny", "role":"allow"},
            {"id":"always", "role":"other"},
            {"id":"reject", "role":"deny"}
        ]});
        for action in [
            json!({"source":"missing"}),
            json!({"source":"screen","omittedBytes":1}),
        ] {
            row["action"] = action;
            assert!(!pick("deny").offered(&row, true));
            assert!(!pick("always").offered(&row, true));
            assert!(pick("reject").offered(&row, true));
        }
        for action in [
            json!({"source":"hook","redacted":true,"command":"[redacted]","target":"atlas"}),
            json!({"source":"hook","redacted":true,"target":"[redacted]","omittedBytes":1}),
        ] {
            row["action"] = action;
            assert!(!pick("deny").offered(&row, true));
            assert!(!pick("reject").offered(&row, true));
        }
        row["action"] = json!({"source":"hook","redacted":true,"command":"show [redacted]"});
        assert!(pick("deny").offered(&row, true));
    }

    #[test]
    fn a_form_needs_the_entire_target_even_when_the_answer_says_no() {
        let ask = serde_json::from_value::<Ask>(json!({
            "stream":"s", "requestId":"q", "requestRev":"r",
            "answers":[{"questionId":"confirm","optionIds":["deny"]}]
        }))
        .unwrap();
        let mut row = json!({
            "action":{"kind":"question","subjectKind":"text","source":"hook","target":"atlas"},
            "form":{"questions":[{"id":"confirm","prompt":"Proceed?","multi":false,
                "allowText":false,"options":[{"id":"deny","label":"No"}]}]}
        });
        assert!(ask.offered(&row, true));
        row["action"]["omittedBytes"] = json!(1);
        assert!(!ask.offered(&row, true));
        row["action"] = json!({"source":"missing","target":"atlas"});
        assert!(!ask.offered(&row, true));
        row["action"] = json!({"source":"hook","redacted":true,"target":"[redacted]"});
        assert!(!ask.offered(&row, true));
    }

    #[test]
    fn an_old_omp_question_accepts_only_one_fixed_pick() {
        let workspace = crate::tests::offline(Default::default());
        let mut core = workspace.lock();
        core.phase = "following";
        core.cache.forms = true;
        let mut accepts = |agent: &str, request: &Value, answer: Value| {
            let mut ask = json!({"stream":"s", "requestId":"q", "requestRev":"r"});
            ask.as_object_mut()
                .unwrap()
                .extend(answer.as_object().unwrap().clone());
            for row in [
                json!({"kind":"conversation", "id":"c", "generation":"g", "agent":agent, "actions":["answer"]}),
                request.clone(),
            ] {
                core.cache.rows.insert(
                    Key {
                        kind: row["kind"].as_str().unwrap().into(),
                        id: row["id"].as_str().unwrap().into(),
                    },
                    row,
                );
            }
            core.answer_target(&serde_json::from_value(ask).unwrap())
                .is_ok()
        };
        let mut request = json!({
            "kind":"request","id":"q","rev":"r","conversationId":"c","generation":"g","runId":"u",
            "state":"open","responseMode":"live","action":{"kind":"question","target":"atlas"},
            "choices":[{"id":"one","label":"One"},{"id":"reply","label":"Reply","acceptsText":true}]
        });
        let typed = json!({"choiceId":"reply","text":"custom"});
        assert!(accepts("omp", &request, json!({"choiceId":"one"})));
        assert!(!accepts("omp", &request, typed.clone()));
        assert!(accepts("pi", &request, typed));

        request.as_object_mut().unwrap().remove("choices");
        request["form"] = json!({"questions":[{
            "id":"a","prompt":"Pick","required":false,"allowText":true,"multi":false,
            "options":[{"id":"one","label":"One"},{"id":"two","label":"Two"}]
        }]});
        let pick = json!({"answers":[{"questionId":"a","optionIds":["one"]}]});
        assert!(accepts("omp", &request, pick.clone()));
        for answers in [json!([]), json!([{"questionId":"a","text":"custom"}])] {
            let answer = json!({"answers":answers});
            assert!(!accepts("omp", &request, answer.clone()));
            assert!(accepts("pi", &request, answer));
        }
        request["form"]["questions"][0]["multi"] = json!(true);
        assert!(!accepts("omp", &request, pick.clone()));
        for options in [
            json!({"optionIds":["one"],"text":"custom"}),
            json!({"optionIds":["one","two"]}),
        ] {
            let mut field = options;
            field["questionId"] = json!("a");
            let answer = json!({"answers":[field]});
            assert!(!accepts("omp", &request, answer.clone()));
            assert!(accepts("pi", &request, answer));
        }
        request["form"]["questions"][0]["multi"] = json!(false);
        let mut second = request["form"]["questions"][0].clone();
        second["id"] = json!("b");
        request["form"]["questions"]
            .as_array_mut()
            .unwrap()
            .push(second);
        assert!(!accepts("omp", &request, pick.clone()));
        assert!(accepts("pi", &request, pick));
    }
}
