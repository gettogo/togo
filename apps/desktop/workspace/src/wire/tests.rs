use super::*;
use std::fs;
use std::io::{Read as _, Write};
use std::os::unix::fs::{symlink, DirBuilderExt, PermissionsExt};
use std::os::unix::net::{UnixListener, UnixStream};
use std::path::PathBuf;
use std::sync::atomic::{AtomicUsize, Ordering};
use std::thread;

pub(crate) struct Home(pub(crate) PathBuf);

impl Home {
    pub(crate) fn new() -> Self {
        static SERIAL: AtomicUsize = AtomicUsize::new(1);
        let temp = if cfg!(target_os = "macos") {
            "/private/tmp"
        } else {
            "/tmp"
        };
        let home = Path::new(temp).join(format!(
            "togo-wire-{}-{}",
            std::process::id(),
            SERIAL.fetch_add(1, Ordering::Relaxed)
        ));
        let mut builder = fs::DirBuilder::new();
        builder.mode(0o700);
        builder.create(&home).unwrap();
        builder.create(home.join("run")).unwrap();
        Self(home)
    }

    pub(crate) fn listen(&self) -> UnixListener {
        let path = socket::path(&self.0).unwrap();
        let listener = UnixListener::bind(&path).unwrap();
        fs::set_permissions(path, fs::Permissions::from_mode(0o600)).unwrap();
        listener
    }
}

impl Drop for Home {
    fn drop(&mut self) {
        let _ = fs::remove_dir_all(&self.0);
    }
}

fn fake(server: impl FnOnce(&mut UnixStream) + Send + 'static) -> (Home, thread::JoinHandle<()>) {
    let home = Home::new();
    let listener = home.listen();
    let join = thread::spawn(move || {
        let (mut s, _) = listener.accept().unwrap();
        s.set_read_timeout(Some(TIMEOUT)).unwrap();
        s.set_write_timeout(Some(TIMEOUT)).unwrap();
        server(&mut s);
    });
    (home, join)
}

pub(crate) fn receive(s: &mut UnixStream, id: u64, method: &str) -> Value {
    let mut header = [0; 4];
    s.read_exact(&mut header).unwrap();
    let len = u32::from_be_bytes(header) as usize;
    assert!((1..=MAX_FRAME).contains(&len));
    let mut bytes = vec![0; len];
    s.read_exact(&mut bytes).unwrap();
    let v: Value = serde_json::from_slice(&bytes).unwrap();
    let p = &v["params"];
    assert_eq!(
        v,
        json!({"jsonrpc":"2.0","id":id,"method":method,"params":p})
    );
    match method {
        "hello" | "workspace.open" | "workspace.follow" => {}
        "workspace.command" => assert_eq!(p["op"], "answer"),
        "workspace.read" => assert!(matches!(
            p["view"].as_str(),
            Some("snapshot" | "messages" | "message" | "body" | "patch")
        )),
        _ => panic!("forbidden request"),
    }
    p.clone()
}

pub(crate) fn frame(value: Value) -> Vec<u8> {
    let body = serde_json::to_vec(&value).unwrap();
    let mut bytes = (body.len() as u32).to_be_bytes().to_vec();
    bytes.extend_from_slice(&body);
    bytes
}

pub(crate) fn reply(s: &mut UnixStream, id: u64, result: Value) {
    s.write_all(&frame(json!({"jsonrpc":"2.0","id":id,"result":result})))
        .unwrap();
}

pub(crate) fn hello(s: &mut UnixStream, caps: Value) {
    let call = receive(s, 1, "hello");
    assert_eq!(call["protocol"], 1);
    assert_eq!(call["capabilities"], json!(["workspace.v1"]));
    reply(
        s,
        1,
        json!({"protocol":1,"helper":{"hostname":"desk","version":"2.0",
          "os":"darwin","arch":"arm64"},"capabilities":caps}),
    );
}

fn open(s: &mut UnixStream, limit: usize) {
    hello(s, json!(["session.v1", "workspace.v1"]));
    assert_eq!(
        receive(s, 2, "workspace.open"),
        json!({"features":["forms.v1"],"maxFrame":MAX_FRAME})
    );
    reply(
        s,
        2,
        json!({"hostId":"h","epoch":"e","features":[],"maxFrame":limit,"routes":[]}),
    );
}

fn follow(s: &mut UnixStream) {
    open(s, MAX_FRAME);
    assert_eq!(receive(s, 3, "workspace.follow"), json!({"after":"p0"}));
    reply(s, 3, json!({"after":"p0"}));
}

pub(crate) fn event(p: Value) -> Vec<u8> {
    frame(json!({"jsonrpc":"2.0","method":"workspace.event","params":p}))
}

fn update() -> Value {
    json!({"previous":"p0","cursor":"p1","put":[],"remove":[]})
}

pub(crate) fn no_more(s: &mut UnixStream) {
    assert_eq!(s.read(&mut [0]).unwrap(), 0, "unexpected outbound RPC");
}

#[test]
fn path_budget_counts_bytes_including_the_socket_and_terminator() {
    let prefix = "/é";
    let home = format!(
        "{}{}",
        prefix,
        "a".repeat(103 - prefix.len() - "/run/togo.sock".len())
    );
    assert_eq!(
        socket::path(Path::new(&home)).unwrap().as_os_str().len(),
        103
    );
    assert_eq!(socket::path(Path::new(&(home + "a"))), Err(Error::Limit));
    assert_eq!(socket::path(Path::new("")), Err(Error::Invalid));
    assert_eq!(
        socket::path(Path::new("/here/../there")),
        Err(Error::Invalid)
    );
}

#[test]
fn only_the_private_socket_is_eligible() {
    let home = Home::new();
    let path = socket::path(&home.0).unwrap();
    assert!(matches!(Connection::connect(&home.0), Err(Error::Offline)));
    fs::write(&path, []).unwrap();
    assert!(matches!(Connection::connect(&home.0), Err(Error::Invalid)));
    fs::remove_file(&path).unwrap();
    let listener = home.listen();
    listener.set_nonblocking(true).unwrap();
    let alias = Home::new();
    symlink(&path, socket::path(&alias.0).unwrap()).unwrap();
    assert!(matches!(Connection::connect(&alias.0), Err(Error::Invalid)));
    for dir in [&home.0, &home.0.join("run"), &path] {
        let saved = fs::metadata(dir).unwrap().permissions();
        fs::set_permissions(dir, fs::Permissions::from_mode(0o755)).unwrap();
        assert!(matches!(Connection::connect(&home.0), Err(Error::Invalid)));
        fs::set_permissions(dir, saved).unwrap();
    }
    assert_eq!(
        listener.accept().unwrap_err().kind(),
        std::io::ErrorKind::WouldBlock
    );
}

#[test]
fn negotiation_must_finish_before_the_first_read() {
    let (home, join) = fake(|s| {
        hello(s, json!(["session.v1"]));
        no_more(s);
    });
    assert!(matches!(
        Connection::connect(&home.0),
        Err(Error::Unsupported)
    ));
    join.join().unwrap();
    let (home, join) = fake(|s| {
        open(s, 512);
        no_more(s);
    });
    let (mut c, info) = Connection::connect(&home.0).unwrap();
    assert_eq!(
        (
            info.host_id.as_str(),
            info.epoch.as_str(),
            info.machine.as_str()
        ),
        ("h", "e", "desk")
    );
    assert_eq!(c.limit, 512);
    assert_eq!(
        c.read(Read::Snapshot {
            page: Some("é".repeat(220))
        }),
        Err(Error::Limit)
    );
    drop(c);
    join.join().unwrap();
}

#[test]
fn only_read_views_and_follow_are_sent_even_with_method_names_as_input() {
    let (home, join) = fake(|s| {
        open(s, MAX_FRAME);
        let queries = [
            json!({"view":"snapshot","page":"workspace.command"}),
            json!({"view":"messages","conversationId":"c","direction":"before",
                   "messageId":"m","page":"patch"}),
            json!({"view":"message","conversationId":"c","messageId":"receipt"}),
            json!({"view":"body","messageId":"m","messageRev":"1","page":"mark"}),
            json!({"view":"patch","changeId":"d","changeRev":"2","page":"follow"}),
        ];
        for (i, p) in queries.into_iter().enumerate() {
            let id = 3 + i as u64;
            assert_eq!(receive(s, id, "workspace.read"), p);
            reply(s, id, json!({"cursor":"p0","items":[]}));
        }
        assert_eq!(receive(s, 8, "workspace.follow"), json!({"after":"p0"}));
        reply(s, 8, json!({"after":"p0"}));
        no_more(s);
    });
    let (mut c, _) = Connection::connect(&home.0).unwrap();
    for query in [
        Read::Snapshot {
            page: Some("workspace.command".into()),
        },
        Read::Older {
            conversation: "c".into(),
            before: "m".into(),
            page: Some("patch".into()),
        },
        Read::Message {
            conversation: "c".into(),
            id: "receipt".into(),
        },
        Read::Body {
            id: "m".into(),
            rev: "1".into(),
            page: Some("mark".into()),
        },
        Read::Patch {
            id: "d".into(),
            rev: "2".into(),
            page: Some("follow".into()),
        },
    ] {
        assert_eq!(c.read(query).unwrap()["cursor"], "p0");
    }
    c.follow("p0").unwrap();
    assert_eq!(c.follow("p1"), Err(Error::Busy));
    drop(c);
    join.join().unwrap();
}

#[test]
fn intervening_events_await_their_turn_while_a_point_read_finishes() {
    let (home, join) = fake(|s| {
        follow(s);
        receive(s, 4, "workspace.read");
        for piece in event(update()).chunks(3) {
            s.write_all(piece).unwrap();
        }
        reply(s, 4, json!({"cursor":"p2","items":[]}));
        s.write_all(&event(json!({"reset":"cursor_expired"})))
            .unwrap();
        no_more(s);
    });
    let (mut c, _) = Connection::connect(&home.0).unwrap();
    c.follow("p0").unwrap();
    let repaired = c
        .read(Read::Message {
            conversation: "c".into(),
            id: "m".into(),
        })
        .unwrap();
    assert_eq!(repaired["cursor"], "p2");
    assert_eq!(c.poll(Duration::ZERO), Ok(Some(update())));
    assert_eq!(c.poll(TIMEOUT), Ok(Some(json!({"reset":"cursor_expired"}))));
    join.join().unwrap();
}

#[test]
fn a_scope_reset_invalidates_a_read_and_the_buffered_events_before_its_reply() {
    let (home, join) = fake(|s| {
        follow(s);
        receive(s, 4, "workspace.read");
        s.write_all(&event(update())).unwrap();
        s.write_all(&event(json!({"reset":"scope_changed"})))
            .unwrap();
        no_more(s);
    });
    let (mut c, _) = Connection::connect(&home.0).unwrap();
    c.follow("p0").unwrap();
    assert_eq!(c.read(Read::Snapshot { page: None }), Err(Error::Scope));
    assert_eq!(c.poll(Duration::ZERO), Err(Error::Offline));
    join.join().unwrap();
}

#[test]
fn events_are_bounded_during_repair() {
    let (home, join) = fake(|s| {
        follow(s);
        receive(s, 4, "workspace.read");
        for _ in 0..=MAX_EVENTS {
            s.write_all(&event(update())).unwrap();
        }
        no_more(s);
    });
    let (mut c, _) = Connection::connect(&home.0).unwrap();
    c.follow("p0").unwrap();
    assert_eq!(c.read(Read::Snapshot { page: None }), Err(Error::Limit));
    join.join().unwrap();
}

#[test]
fn poll_keeps_partial_header_and_payload_across_short_waits() {
    let (home, join) = fake(|s| {
        follow(s);
        let bytes = event(update());
        s.write_all(&bytes[..2]).unwrap();
        receive(s, 4, "workspace.read");
        s.write_all(&bytes[2..15]).unwrap();
        s.write_all(&bytes[15..]).unwrap();
        reply(s, 4, json!({"items":[],"cursor":"p3"}));
    });
    let (mut c, _) = Connection::connect(&home.0).unwrap();
    c.follow("p0").unwrap();
    assert_eq!(c.poll(Duration::from_millis(30)), Ok(None));
    c.read(Read::Snapshot { page: None }).unwrap();
    assert_eq!(c.poll(Duration::ZERO), Ok(Some(update())));
    join.join().unwrap();
}

#[test]
fn reject_wrong_reply_wrong_ack_or_event_before_confirmation() {
    for bytes in [
        frame(json!({"jsonrpc":"2.0","id":4,"result":{"after":"p0"}})),
        frame(json!({"jsonrpc":"2.0","id":3,"result":{"after":"wrong"}})),
        frame(json!({"jsonrpc":"2.0","id":3,"result":{"after":"p0"},"error":null})),
        event(update()),
        vec![0; 4],
        vec![0, 0, 0, 1, 0xff],
    ] {
        let (home, join) = fake(move |s| {
            open(s, MAX_FRAME);
            receive(s, 3, "workspace.follow");
            s.write_all(&bytes).unwrap();
            no_more(s);
        });
        let (mut c, _) = Connection::connect(&home.0).unwrap();
        assert_eq!(c.follow("p0"), Err(Error::Invalid));
        join.join().unwrap();
    }
}

#[test]
fn excessive_or_unfinished_reply_ends_the_connection() {
    for (bytes, err) in [
        (513u32.to_be_bytes().to_vec(), Error::Limit),
        (vec![0, 0], Error::Offline),
        (vec![0, 0, 0, 8, b'{'], Error::Offline),
    ] {
        let (home, join) = fake(move |s| {
            open(s, 512);
            receive(s, 3, "workspace.read");
            s.write_all(&bytes).unwrap();
        });
        let (mut c, _) = Connection::connect(&home.0).unwrap();
        assert_eq!(c.read(Read::Snapshot { page: None }), Err(err));
        assert_eq!(c.poll(Duration::ZERO), Err(Error::Offline));
        join.join().unwrap();
    }
}
