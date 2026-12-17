//! The window boundary, checked through Tauri's own access control with
//! the app's real capabilities and context.

use crate::menu;
use serde_json::{json, Value};
use std::collections::BTreeSet;
use tauri::{
    ipc::{CallbackFn, InvokeBody},
    test::{get_ipc_response, mock_builder, MockRuntime, INVOKE_KEY},
    webview::InvokeRequest,
    App, WebviewUrl, WebviewWindow, WebviewWindowBuilder,
};

const FIVE: [&str; 5] = [
    "workspace_subscribe",
    "workspace_ack",
    "workspace_older",
    "workspace_body",
    "workspace_draft",
];

fn app() -> (App<MockRuntime>, WebviewWindow<MockRuntime>) {
    let app = togo_workspace::register(mock_builder())
        // The test form skips a second embedded Info.plist; the ACL is the same.
        .build(tauri::generate_context!(test = true))
        .expect("mock app");
    let window = WebviewWindowBuilder::new(&app, "main", WebviewUrl::default())
        .build()
        .expect("mock window");
    (app, window)
}

fn call(
    window: &WebviewWindow<MockRuntime>,
    cmd: &str,
    url: &str,
    body: Value,
) -> Result<Value, Value> {
    let request = InvokeRequest {
        cmd: cmd.into(),
        callback: CallbackFn(0),
        error: CallbackFn(1),
        url: url.parse().unwrap(),
        body: InvokeBody::Json(body),
        headers: Default::default(),
        invoke_key: INVOKE_KEY.into(),
    };
    get_ipc_response(window, request).map(|r| r.deserialize::<Value>().unwrap())
}

fn refused(result: &Result<Value, Value>) -> bool {
    matches!(result, Err(e) if e.to_string().contains("not allowed"))
}

const LOCAL: &str = "tauri://localhost/index.html";

#[test]
fn capability_lists_exactly_five_and_no_remote() {
    let text = include_str!("../capabilities/window.json");
    let cap: Value = serde_json::from_str(text).unwrap();
    let granted: BTreeSet<_> = cap["permissions"]
        .as_array()
        .unwrap()
        .iter()
        .map(|p| p.as_str().unwrap().to_owned())
        .collect();
    let wanted: BTreeSet<_> = FIVE
        .iter()
        .map(|c| format!("allow-{}", c.replace('_', "-")))
        .collect();
    assert_eq!(granted, wanted);
    assert!(cap.get("remote").is_none());
    let dir = std::fs::read_dir(concat!(env!("CARGO_MANIFEST_DIR"), "/capabilities")).unwrap();
    assert_eq!(dir.count(), 1, "one capability file");
}

#[test]
fn the_five_pass_the_check_locally() {
    let (_app, window) = app();
    let ask = json!({"ask": {"stream": "none", "seq": 1}});
    let result = call(&window, "workspace_ack", LOCAL, ask);
    // Past the check, the library itself answers: this stream is unknown.
    assert_eq!(result.unwrap()["error"], "stale");
    for cmd in FIVE {
        assert!(
            !refused(&call(&window, cmd, LOCAL, json!({}))),
            "{cmd} refused"
        );
    }
}

#[test]
fn anything_else_is_refused_before_it_runs() {
    let (_app, window) = app();
    for cmd in [
        "workspace_command",
        "plugin:window|start_dragging",
        "plugin:window|close",
        "plugin:webview|create_webview_window",
        "plugin:event|listen",
        "plugin:event|emit",
        "plugin:app|version",
        "plugin:path|resolve_directory",
        "plugin:menu|new",
        "plugin:resources|close",
        "plugin:shell|open",
        "plugin:fs|read_file",
        "plugin:single-instance|anything",
    ] {
        assert!(
            refused(&call(&window, cmd, LOCAL, json!({}))),
            "{cmd} allowed"
        );
    }
}

#[test]
fn a_foreign_origin_is_refused() {
    let (_app, window) = app();
    let ask = json!({"ask": {"stream": "none", "seq": 1}});
    for url in [
        "https://example.com/",
        "http://localhost:1421/",
        "tauri://localhost.example/",
    ] {
        for cmd in FIVE {
            assert!(
                refused(&call(&window, cmd, url, ask.clone())),
                "{cmd} from {url}"
            );
        }
    }
}

#[test]
fn navigation_stays_on_the_app() {
    use crate::windows::allowed;
    assert!(allowed(&"tauri://localhost/index.html".parse().unwrap()));
    for url in [
        "https://example.com/",
        "file:///etc/hosts",
        "tauri://evil.localhost/",
        "http://localhost:1421/",
    ] {
        assert!(!allowed(&url.parse().unwrap()), "{url}");
    }
}

#[test]
fn menu_events_have_fixed_names() {
    assert_eq!(menu::PAGE_EVENTS, ["find", "split", "focus"]);
    assert_eq!(
        menu::script("find"),
        "window.dispatchEvent(new CustomEvent('togo:find'))"
    );
}

#[test]
fn closing_waits_no_longer_than_its_deadline() {
    use crate::closing::{settle, WAIT};
    use std::time::{Duration, Instant};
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
