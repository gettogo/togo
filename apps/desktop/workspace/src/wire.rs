//! One private workspace stream. The writer has no raw RPC entry point.

mod socket;
#[cfg(test)]
pub(crate) mod tests;

use serde::Deserialize;
use serde_json::{json, Value};
use std::collections::VecDeque;
use std::path::Path;
use std::time::{Duration, Instant};

const MAX_FRAME: usize = 1 << 20;
const MAX_EVENTS: usize = 32;
const MAX_BACKLOG: usize = 4 << 20;
const TIMEOUT: Duration = Duration::from_secs(5);

#[derive(Debug, Eq, PartialEq)]
pub(crate) enum Error {
    Offline,
    Unsupported,
    Invalid,
    Expired,
    Scope,
    Limit,
    Busy,
    Stale,
}

#[derive(Debug)]
pub(crate) struct Opened {
    pub(crate) host_id: String,
    pub(crate) epoch: String,
    pub(crate) forms: bool,
    pub(crate) machine: String,
}

pub(crate) enum Read {
    Snapshot {
        page: Option<String>,
    },
    Older {
        conversation: String,
        before: String,
        page: Option<String>,
    },
    Message {
        conversation: String,
        id: String,
    },
    Body {
        id: String,
        rev: String,
        page: Option<String>,
    },
    Patch {
        id: String,
        rev: String,
        page: Option<String>,
    },
}

enum Request<'a> {
    Hello,
    Open,
    Read(Read),
    Follow(&'a str),
    Answer(&'a crate::answers::Command),
}

fn required(s: &str) -> Result<&str, Error> {
    if s.is_empty() {
        Err(Error::Invalid)
    } else {
        Ok(s)
    }
}

impl Read {
    fn params(self) -> Result<Value, Error> {
        let (mut params, page) = match self {
            Self::Snapshot { page } => (json!({"view":"snapshot"}), page),
            Self::Older {
                conversation,
                before,
                page,
            } => (
                json!({"view":"messages", "conversationId":required(&conversation)?,
                       "direction":"before", "messageId":required(&before)?}),
                page,
            ),
            Self::Message { conversation, id } => (
                json!({"view":"message", "conversationId":required(&conversation)?,
                       "messageId":required(&id)?}),
                None,
            ),
            Self::Body { id, rev, page } => (
                json!({"view":"body", "messageId":required(&id)?, "messageRev":required(&rev)?}),
                page,
            ),
            Self::Patch { id, rev, page } => (
                json!({"view":"patch", "changeId":required(&id)?, "changeRev":required(&rev)?}),
                page,
            ),
        };
        if let Some(token) = page {
            params["page"] = json!(required(&token)?);
        }
        Ok(params)
    }
}

#[cfg(test)]
pub(crate) fn encode_read(query: Read, id: u64) -> Result<Value, Error> {
    let bytes = Request::Read(query).encode(id, MAX_FRAME)?;
    serde_json::from_slice(&bytes).map_err(|_| Error::Invalid)
}

impl Request<'_> {
    fn encode(self, id: u64, limit: usize) -> Result<Vec<u8>, Error> {
        let (method, params) = match self {
            Self::Hello => (
                "hello",
                json!({"protocol":1, "client":{"name":"desktop","version":"2.0"},
                       "capabilities":["workspace.v1"]}),
            ),
            Self::Open => (
                "workspace.open",
                json!({"features":["forms.v1"], "maxFrame":MAX_FRAME}),
            ),
            Self::Answer(command) => ("workspace.command", command.params()),
            Self::Read(query) => ("workspace.read", query.params()?),
            Self::Follow(after) => ("workspace.follow", json!({"after":required(after)?})),
        };
        let frame = json!({"jsonrpc":"2.0", "id":id, "method":method, "params":params});
        let body = serde_json::to_vec(&frame).map_err(|_| Error::Invalid)?;
        if body.len() > limit {
            return Err(Error::Limit);
        }
        Ok(body)
    }
}

// Distinct strict shapes reject ambiguous frames, even an extra null id on an event.
#[derive(Deserialize)]
#[serde(untagged, deny_unknown_fields)]
enum Envelope {
    Success {
        jsonrpc: String,
        id: u64,
        result: Value,
    },
    Failure {
        jsonrpc: String,
        id: u64,
        error: Failure,
    },
    Notification {
        jsonrpc: String,
        method: String,
        params: Value,
    },
}

#[derive(Deserialize)]
struct Failure {
    code: i32,
    message: String,
    data: Option<Value>,
}

impl Failure {
    fn classify(self) -> Error {
        let reason = self.data.as_ref().and_then(|v| v["reason"].as_str());
        match (self.code, reason) {
            (-32005 | -32601, _) => Error::Unsupported,
            (-32006, Some("cursor_expired" | "page_expired" | "epoch_changed")) => Error::Expired,
            (-32006, Some("scope_changed")) => Error::Scope,
            (-32006, Some("busy")) | (-32002, _) => Error::Busy,
            (-32001, _) => Error::Stale,
            (-32603, _) => Error::Offline,
            _ => Error::Invalid,
        }
    }
}

pub(crate) enum Incoming {
    Reply(Result<Value, Error>),
    Event(Value),
}

pub(crate) fn decode(
    bytes: &[u8],
    expected: Option<u64>,
    following: bool,
) -> Result<Incoming, Error> {
    let msg = serde_json::from_slice::<Envelope>(bytes).map_err(|_| Error::Invalid)?;
    match msg {
        Envelope::Success {
            jsonrpc,
            id,
            result,
        } if jsonrpc == "2.0" && Some(id) == expected && result.is_object() => {
            Ok(Incoming::Reply(Ok(result)))
        }
        Envelope::Failure { jsonrpc, id, error }
            if jsonrpc == "2.0" && Some(id) == expected && !error.message.is_empty() =>
        {
            Ok(Incoming::Reply(Err(error.classify())))
        }
        Envelope::Notification {
            jsonrpc,
            method,
            params,
        } if jsonrpc == "2.0" && method == "workspace.event" && following => {
            let object = params.as_object().ok_or(Error::Invalid)?;
            if let Some(reset) = object.get("reset") {
                if object.len() != 1
                    || !matches!(
                        reset.as_str(),
                        Some("scope_changed" | "cursor_expired" | "frame_limit")
                    )
                {
                    return Err(Error::Invalid);
                }
            } else if !params["put"].is_array()
                || !params["remove"].is_array()
                || !params["previous"].is_string()
                || !params["cursor"].is_string()
            {
                return Err(Error::Invalid);
            }
            Ok(Incoming::Event(params))
        }
        _ => Err(Error::Invalid),
    }
}

pub(crate) struct Connection {
    socket: socket::Frames,
    next: u64,
    limit: usize,
    following: bool,
    events: VecDeque<(Value, usize)>,
    queued: usize,
}

impl Connection {
    pub(crate) fn connect(home: &Path) -> Result<(Self, Opened), Error> {
        let mut conn = Self {
            socket: socket::Frames::connect(home)?,
            next: 1,
            limit: MAX_FRAME,
            following: false,
            events: VecDeque::new(),
            queued: 0,
        };
        let hello = conn.call(Request::Hello)?;
        let caps = hello["capabilities"].as_array().ok_or(Error::Unsupported)?;
        if hello["protocol"] != 1 || !caps.iter().any(|v| v == "workspace.v1") {
            return Err(Error::Unsupported);
        }
        let machine = hello["helper"]["hostname"]
            .as_str()
            .ok_or(Error::Invalid)?
            .to_owned();
        let open = conn.call(Request::Open)?;
        let limit = open["maxFrame"].as_u64().ok_or(Error::Invalid)?;
        if !(1..=MAX_FRAME as u64).contains(&limit) {
            return Err(Error::Limit);
        }
        let forms = open["features"] == json!(["forms.v1"]);
        if (!forms && open["features"] != json!([])) || !open["routes"].is_array() {
            return Err(Error::Invalid);
        }
        conn.limit = limit as usize;
        let opened = Opened {
            forms,
            host_id: required(open["hostId"].as_str().ok_or(Error::Invalid)?)?.to_owned(),
            epoch: required(open["epoch"].as_str().ok_or(Error::Invalid)?)?.to_owned(),
            machine,
        };
        Ok((conn, opened))
    }

    pub(crate) fn read(&mut self, query: Read) -> Result<Value, Error> {
        let page = self.call(Request::Read(query))?;
        if !page["items"].is_array()
            || page["cursor"].as_str().is_none_or(str::is_empty)
            || page
                .get("next")
                .is_some_and(|v| v.as_str().is_none_or(str::is_empty))
        {
            self.retire();
            return Err(Error::Invalid);
        }
        Ok(page)
    }

    pub(crate) fn follow(&mut self, after: &str) -> Result<(), Error> {
        if self.following {
            return Err(Error::Busy);
        }
        let reply = self.call(Request::Follow(after))?;
        if reply != json!({"after": after}) {
            self.retire();
            return Err(Error::Invalid);
        }
        self.following = true;
        Ok(())
    }

    /// Events read before a reply must take effect before exposing that reply.
    /// Never consult the socket here: later frames belong to the next poll.
    pub(crate) fn queued_event(&mut self) -> Option<Value> {
        let (event, size) = self.events.pop_front()?;
        self.queued -= size;
        Some(event)
    }

    pub(crate) fn poll(&mut self, wait: Duration) -> Result<Option<Value>, Error> {
        if let Some(event) = self.queued_event() {
            return Ok(Some(event));
        }
        let until = Instant::now().checked_add(wait).ok_or(Error::Limit)?;
        let result = self.socket.receive(until, self.limit).and_then(|frame| {
            let Some(bytes) = frame else { return Ok(None) };
            match decode(&bytes, None, self.following)? {
                Incoming::Event(event) => Ok(Some(event)),
                Incoming::Reply(_) => Err(Error::Invalid),
            }
        });
        if result.is_err() || matches!(&result, Ok(Some(v)) if v.get("reset").is_some()) {
            self.retire();
        }
        result
    }

    pub(super) fn answer(
        &mut self,
        command: &crate::answers::Command,
        sent: &mut bool,
    ) -> Result<Value, Error> {
        self.call_once(Request::Answer(command), sent)
    }

    fn call(&mut self, request: Request<'_>) -> Result<Value, Error> {
        self.call_once(request, &mut false)
    }

    fn call_once(&mut self, request: Request<'_>, sent: &mut bool) -> Result<Value, Error> {
        let id = self.next;
        self.next = id.checked_add(1).ok_or(Error::Limit)?;
        let bytes = request.encode(id, self.limit)?;
        let result = self.exchange(id, &bytes, sent);
        if let Err(e) = &result {
            if !matches!(e, Error::Busy | Error::Stale) {
                self.retire();
            }
        }
        result
    }

    fn exchange(&mut self, id: u64, bytes: &[u8], sent: &mut bool) -> Result<Value, Error> {
        let until = Instant::now() + TIMEOUT;
        self.socket.send(bytes, until)?;
        *sent = true;
        loop {
            if Instant::now() >= until {
                return Err(Error::Offline);
            }
            let bytes = self
                .socket
                .receive(until, self.limit)?
                .ok_or(Error::Offline)?;
            if Instant::now() >= until {
                return Err(Error::Offline);
            }
            match decode(&bytes, Some(id), self.following)? {
                Incoming::Reply(result) => return result,
                Incoming::Event(event) => {
                    // A point read in progress belongs to the old selection.
                    // Never let its answer through after a scope change or reset.
                    if let Some(reason) = event["reset"].as_str() {
                        return Err(if reason == "scope_changed" {
                            Error::Scope
                        } else {
                            Error::Expired
                        });
                    }
                    if self.events.len() >= MAX_EVENTS || self.queued + bytes.len() > MAX_BACKLOG {
                        return Err(Error::Limit);
                    }
                    self.queued += bytes.len();
                    self.events.push_back((event, bytes.len()));
                }
            }
        }
    }

    fn retire(&mut self) {
        self.socket.close();
        self.events.clear();
        self.queued = 0;
        self.following = false;
    }
}
