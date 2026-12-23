//! Synthetic helper, real socket, workspace writer, on-disk copy and window stream.
//! Each accepted peer checks every frame it reads, even across a reconnect.
use crate::{
    window::Signal,
    wire::tests::{event, frame, hello, no_more, receive, reply, Home},
    Workspace,
};
use serde_json::{json, Value};
use std::{
    io::{ErrorKind, Write},
    os::unix::net::{UnixListener, UnixStream},
    sync::mpsc::Receiver,
    thread,
    time::{Duration, Instant},
};

const WAIT: Duration = Duration::from_secs(8);
const START: &str = "Hello 👋";
const FINAL: &str = "Hello 👋 café";

fn chat() -> Value {
    json!({
        "kind":"conversation", "id":"c", "rev":"1", "title":"Test",
        "projectId":"p", "agent":"pi", "generation":"g", "route":"terminal",
        "availability":"online", "actions":[], "history":"complete",
        "latestMessageId":"m", "updatedAt":"2026-12-16T12:00:00Z"
    })
}

fn message(rev: &str, body: &str) -> Value {
    json!({
        "kind":"message", "id":"m", "rev":rev, "conversationId":"c",
        "position":"9007199254740993", "author":"agent", "state":"streaming",
        "at":"2026-12-16T12:00:00Z", "body":body
    })
}

fn start() -> (Home, UnixListener, Workspace) {
    let home = Home::new();
    let listener = home.listen();
    listener.set_nonblocking(true).unwrap();
    let workspace = Workspace::start(&home.0, "disposable-installation").unwrap();
    (home, listener, workspace)
}

fn accept(listener: &UnixListener, host: &str, epoch: &str) -> UnixStream {
    accept_features(listener, host, epoch, json!([]))
}

fn accept_features(
    listener: &UnixListener,
    host: &str,
    epoch: &str,
    features: Value,
) -> UnixStream {
    let until = Instant::now() + WAIT;
    let mut peer = loop {
        match listener.accept() {
            Ok((socket, _)) => break socket,
            Err(e) if e.kind() == ErrorKind::WouldBlock && Instant::now() < until => {
                thread::sleep(Duration::from_millis(5))
            }
            Err(e) => panic!("missing connection: {e}"),
        }
    };
    // Darwin inherits O_NONBLOCK from the listener. Only accept should poll.
    peer.set_nonblocking(false).unwrap();
    peer.set_read_timeout(Some(WAIT)).unwrap();
    peer.set_write_timeout(Some(WAIT)).unwrap();
    hello(&mut peer, json!(["workspace.v1"]));
    assert_eq!(
        receive(&mut peer, 2, "workspace.open"),
        json!({"features":["forms.v1"],"maxFrame":1048576})
    );
    reply(
        &mut peer,
        2,
        json!({
            "hostId":host, "epoch":epoch, "features":features, "maxFrame":1048576, "routes":[]
        }),
    );
    peer
}

fn follow(peer: &mut UnixStream, id: u64, cursor: &str) {
    let params = receive(peer, id, "workspace.follow");
    assert_eq!(params, json!({"after":cursor}));
    reply(peer, id, params);
}

fn snapshot(peer: &mut UnixStream, cursor: &str, rev: &str, text: &str) {
    assert_eq!(
        receive(peer, 3, "workspace.read"),
        json!({"view":"snapshot"})
    );
    reply(
        peer,
        3,
        json!({"cursor":cursor,"items":[chat(),message(rev,text)]}),
    );
    follow(peer, 4, cursor);
}

struct Window<'a> {
    ws: &'a Workspace,
    label: &'a str,
    stream: String,
    signals: Receiver<Signal>,
    seq: u64,
}

impl<'a> Window<'a> {
    fn subscribe(ws: &'a Workspace, label: &'a str) -> Self {
        let (stream, signals) = ws.subscribe(label);
        Self {
            ws,
            label,
            stream,
            signals,
            seq: 0,
        }
    }

    fn next(&mut self, until: Instant) -> Value {
        loop {
            match self
                .signals
                .recv_timeout(until.saturating_duration_since(Instant::now()))
                .unwrap()
            {
                Signal::Close => panic!("window unexpectedly retired"),
                Signal::Ready => {
                    if let Some(value) = self.ws.next(self.label, &self.stream) {
                        self.seq += 1;
                        assert_eq!(value["stream"], self.stream);
                        assert_eq!(value["seq"], self.seq);
                        return value;
                    }
                }
            }
        }
    }

    fn until(&mut self, kind: &str) -> Value {
        let until = Instant::now() + WAIT;
        loop {
            let value = self.next(until);
            assert_eq!(self.ws.ack(self.label, &self.stream, self.seq)["ok"], true);
            if value["type"] == kind {
                return value;
            }
            assert_eq!(value["type"], "connection", "unexpected event: {value}");
        }
    }

    fn expect_close(&self) {
        let until = Instant::now() + WAIT;
        loop {
            match self
                .signals
                .recv_timeout(until.saturating_duration_since(Instant::now()))
                .unwrap()
            {
                Signal::Close => break,
                Signal::Ready => assert!(self.ws.next(self.label, &self.stream).is_none()),
            }
        }
    }
}

fn canonical(copy: Value) -> Value {
    assert_eq!(copy["part"], 0);
    assert_eq!(copy["last"], true);
    assert_eq!(copy["entries"], json!([chat(), message("3", FINAL)]));
    assert_eq!(copy["cursor"], "p2");
    json!({
        "hostId":copy["hostId"], "epoch":copy["epoch"], "cursor":copy["cursor"],
        "entries":copy["entries"], "drafts":copy["drafts"]
    })
}

// No cached pages or cursor: the comparison uses an independent workspace.
fn fresh_copy() -> Value {
    let (_home, listener, ws) = start();
    let mut peer = accept(&listener, "a", "e");
    snapshot(&mut peer, "p2", "3", FINAL);
    let clean = canonical(Window::subscribe(&ws, "fresh").until("copy"));
    drop(ws);
    no_more(&mut peer);
    clean
}

#[test]
fn interrupted_snapshot_starts_over_without_exposing_an_unfinished_page() {
    let (_home, listener, ws) = start();
    let mut viewer = Window::subscribe(&ws, "page");
    let mut peer = accept(&listener, "a", "e");
    assert_eq!(
        receive(&mut peer, 3, "workspace.read"),
        json!({"view":"snapshot"})
    );
    reply(
        &mut peer,
        3,
        json!({"cursor":"abandoned","items":[message("old","partial")],"next":"b"}),
    );
    assert_eq!(
        receive(&mut peer, 4, "workspace.read"),
        json!({"view":"snapshot","page":"b"})
    );
    let page =
        frame(json!({"jsonrpc":"2.0","id":4,"result":{"items":[chat()],"cursor":"abandoned"}}));
    peer.write_all(&page[..page.len() - 2]).unwrap();
    drop(peer);

    let mut next = accept(&listener, "a", "e");
    snapshot(&mut next, "p2", "3", FINAL);
    let recovered = canonical(viewer.until("copy"));
    drop(ws);
    no_more(&mut next);
    assert_eq!(recovered, fresh_copy());
}

#[test]
fn interrupted_append_replays_from_the_last_whole_event_and_converges() {
    let (_home, listener, ws) = start();
    let mut peer = accept(&listener, "a", "e");
    let mut viewer = Window::subscribe(&ws, "page");
    snapshot(&mut peer, "p0", "1", START);
    assert_eq!(viewer.until("copy")["cursor"], "p0");
    let first = event(json!({
        "previous":"p0","cursor":"p1","put":[],"remove":[],
        "append":[{"id":"m","previousRev":"1","rev":"2","offset":START.len(),"text":" caf"}]
    }));
    peer.write_all(&first).unwrap();
    let first_batch = viewer.until("batch");
    assert_eq!(first_batch["cursor"], "p1");
    assert_eq!(first_batch["grow"][0]["from"], START.encode_utf16().count());
    let second = event(json!({
        "previous":"p1","cursor":"p2","put":[],"remove":[],
        "append":[{"id":"m","previousRev":"2","rev":"3","offset":START.len()+4,"text":"é"}]
    }));
    let lead = second.iter().position(|b| *b == 0xc3).unwrap();
    peer.write_all(&second[..=lead]).unwrap();
    drop(peer);

    let mut next = accept(&listener, "a", "e");
    follow(&mut next, 3, "p1");
    next.write_all(&second).unwrap();
    let batch = viewer.until("batch");
    assert_eq!(batch["cursor"], "p2");
    assert_eq!(
        batch["grow"],
        json!([{
            "key":{"kind":"message","id":"m"}, "rev":"3",
            "from":START.encode_utf16().count()+4,"text":"é"
        }])
    );
    let recovered = canonical(Window::subscribe(&ws, "copy").until("copy"));
    drop(ws);
    no_more(&mut next);
    assert_eq!(recovered, fresh_copy());
}

#[test]
fn another_host_gets_no_read_or_follow_and_cannot_replace_the_copy() {
    let (_home, listener, ws) = start();
    let mut peer = accept(&listener, "a", "e");
    snapshot(&mut peer, "p2", "3", FINAL);
    let mut viewer = Window::subscribe(&ws, "page");
    let known = canonical(viewer.until("copy"));
    drop(peer);

    // Same machine label and epoch, different host identity.
    let mut foreign = accept(&listener, "b", "e");
    no_more(&mut foreign);
    let notice = viewer.until("helperChange");
    assert_eq!(notice["knownHostId"], "a");
    assert_eq!(notice["newHostId"], "b");
    assert!(!notice["encounter"].as_str().unwrap().is_empty());
    let mut later = Window::subscribe(&ws, "other");
    let copy = later.until("copy");
    assert_eq!(copy["state"]["phase"], "offline");
    assert_eq!(canonical(copy), known);
    assert_eq!(
        later.until("helperChange")["encounter"],
        notice["encounter"]
    );
}

#[test]
fn scope_loss_clears_rows_and_drafts_and_retires_a_blocked_window() {
    let (_home, listener, ws) = start();
    let mut peer = accept(&listener, "a", "e");
    snapshot(&mut peer, "p0", "1", START);
    let mut fast = Window::subscribe(&ws, "fast");
    assert_eq!(fast.until("copy")["cursor"], "p0");
    let saved = ws.draft(
        "fast",
        &fast.stream,
        "c".into(),
        None,
        "unshared".into(),
        None,
    );
    assert_eq!(saved["saved"]["text"], "unshared");
    assert_eq!(fast.until("batch")["drafts"][0], saved["saved"]);
    let mut blocked = Window::subscribe(&ws, "blocked");
    assert_eq!(blocked.next(Instant::now() + WAIT)["type"], "copy");

    peer.write_all(&event(json!({"reset":"scope_changed"})))
        .unwrap();
    no_more(&mut peer);
    assert_eq!(fast.until("reset")["reason"], "scope");
    blocked.expect_close();
    assert_eq!(
        ws.draft(
            "blocked",
            &blocked.stream,
            "c".into(),
            None,
            "x".into(),
            None
        )["error"],
        "stale"
    );
    let mut next = accept(&listener, "a", "e");
    assert_eq!(
        receive(&mut next, 3, "workspace.read"),
        json!({"view":"snapshot"})
    );
    reply(&mut next, 3, json!({"cursor":"fresh","items":[]}));
    follow(&mut next, 4, "fresh");
    let copy = Window::subscribe(&ws, "fast").until("copy");
    assert_eq!(copy["cursor"], "fresh");
    assert_eq!(copy["entries"], json!([]));
    assert_eq!(copy["drafts"], json!([]));
    drop(ws);
    no_more(&mut next);
}

#[test]
fn a_replacement_before_a_body_reply_makes_the_old_read_stale() {
    use crate::reads::Query;

    let (_home, listener, ws) = start();
    let mut viewer = Window::subscribe(&ws, "page");
    let mut peer = accept(&listener, "a", "e");
    assert_eq!(
        receive(&mut peer, 3, "workspace.read"),
        json!({"view":"snapshot"})
    );
    let mut large = message("1", "");
    large.as_object_mut().unwrap().remove("body");
    large["bodyRef"] = json!("large");
    large["state"] = json!("complete");
    reply(&mut peer, 3, json!({"cursor":"p0","items":[chat(),large]}));
    follow(&mut peer, 4, "p0");
    let copy = viewer.until("copy");
    assert_eq!(copy["entries"][1]["bodyRef"], "large");
    if copy["state"]["phase"] != "following" {
        assert_eq!(viewer.until("connection")["state"]["phase"], "following");
    }

    let reader = ws.clone();
    let stream = viewer.stream.clone();
    let pending = thread::spawn(move || {
        reader.read(
            "page",
            &stream,
            Query::Body {
                id: "m".into(),
                rev: "1".into(),
            },
        )
    });
    assert_eq!(
        receive(&mut peer, 5, "workspace.read"),
        json!({"view":"body","messageId":"m","messageRev":"1"})
    );
    let mut replacement = message("2", "new text");
    replacement["state"] = json!("complete");
    let mut both = event(json!({
        "previous":"p0","cursor":"p1","put":[replacement],"remove":[]
    }));
    both.extend(frame(json!({
        "jsonrpc":"2.0","id":5,"result":{"cursor":"p0","items":[{"kind":"body","text":"old text"}]}
    })));
    peer.write_all(&both).unwrap();
    let result = pending.join().unwrap();
    assert_eq!(result, json!({"stream":viewer.stream,"error":"stale"}));
    assert_eq!(viewer.until("batch")["entries"], json!([replacement]));
    let current = ws.read(
        "page",
        &viewer.stream,
        Query::Body {
            id: "m".into(),
            rev: "2".into(),
        },
    );
    assert_eq!(current["body"], "new text");
    assert_eq!(current["rev"], "2");
    drop(ws);
    no_more(&mut peer);
}

mod answers;
mod forms;
mod history;
