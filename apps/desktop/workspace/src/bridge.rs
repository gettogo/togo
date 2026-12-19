use super::{answers::Ask, error, reads::Query, reply, window::Signal, Workspace};
use serde::Deserialize;
use serde_json::{json, Value};
use std::{env, path::PathBuf, sync::mpsc::RecvTimeoutError, thread, time::Duration};
use tauri::{ipc::Channel, Builder, Manager, Runtime, WebviewWindow, WindowEvent};

use crate::{cache::Fault, startup::Host};

fn permitted(url: &tauri::Url) -> bool {
    if url.host_str() != Some("localhost") || !url.username().is_empty() || url.password().is_some()
    {
        return false;
    }
    let origin = (url.scheme(), url.port());
    origin == ("tauri", None) || (cfg!(debug_assertions) && origin == ("http", Some(1420)))
}

fn workspace<R: Runtime>(window: &WebviewWindow<R>) -> Option<Workspace> {
    if !permitted(&window.url().ok()?) {
        return None;
    }
    window.state::<Host>().current()
}

// The launcher can create the home just after the webview mounts. Give
// this window the normal connection event and request a new subscription
// once the folder appears. Replacing or closing it drops the wake sender.
fn awaiting_home<R: Runtime>(
    window: WebviewWindow<R>,
    home: PathBuf,
    channel: Channel<Value>,
) -> Value {
    let host = window.state::<Host>();
    let (id, rx) = host.wait(window.label());
    let label = window.label().to_owned();
    let target = window.clone();
    let stream = id.clone();
    let worker = thread::Builder::new()
        .name("workspace-launch".into())
        .spawn(move || loop {
            let available = match rx.recv_timeout(Duration::from_millis(250)) {
                Err(RecvTimeoutError::Disconnected) => break,
                Err(RecvTimeoutError::Timeout) => home.try_exists().unwrap_or(true),
                Ok(_) => false,
            };
            let Some(event) = target.state::<Host>().next(&label, &stream, available) else {
                continue;
            };
            let reset = event["type"] == "reset";
            if !target.url().is_ok_and(|url| permitted(&url))
                || channel.send(event).is_err()
                || reset
            {
                break;
            }
        });
    if worker.is_err() {
        host.cancel_wait(window.label());
        return error("", "busy");
    }
    reply(&id, json!({"ok":true}))
}

#[tauri::command]
async fn workspace_subscribe<R: Runtime>(
    window: WebviewWindow<R>,
    channel: Channel<Value>,
) -> Value {
    if !window.url().is_ok_and(|url| permitted(&url)) {
        return error("", "storage");
    }
    let (Some(home), Ok(installation)) = (
        env::var_os("TOGO_PREVIEW_HOME"),
        env::var("TOGO_PREVIEW_ID"),
    ) else {
        return error("", "storage");
    };
    let home = PathBuf::from(home);
    let opener = window.clone();
    let path = home.clone();
    let opened = tauri::async_runtime::spawn_blocking(move || {
        opener.state::<Host>().open(&path, &installation)
    })
    .await;
    let work = match opened {
        Ok(Ok(Some(work))) => work,
        Ok(Ok(None)) => return awaiting_home(window, home, channel),
        Ok(Err(Fault::Busy)) => return error("", "busy"),
        Ok(Err(Fault::Limit)) => return error("", "limit"),
        _ => return error("", "storage"),
    };
    window.state::<Host>().cancel_wait(window.label());
    let name = window.label().to_owned();
    let (stream, rx) = work.subscribe(&name);
    let id = stream.clone();
    let listener = work.clone();
    let label = name.clone();
    let delivery = thread::Builder::new()
        .name("workspace-window".into())
        .spawn(move || {
            while let Ok(signal) = rx.recv() {
                if !window.url().is_ok_and(|url| permitted(&url)) {
                    break;
                }
                match signal {
                    Signal::Ready => {
                        if let Some(event) = listener.next(&label, &id) {
                            if channel.send(event).is_err() {
                                break;
                            }
                        }
                    }
                    Signal::Close => {
                        if listener.lock().stream(&label, &id).is_some() {
                            let _ = window.destroy();
                        }
                        break;
                    }
                }
            }
            listener.disconnect(&label, &id);
        });
    if delivery.is_err() {
        work.disconnect(&name, &stream);
        return error("", "busy");
    }
    reply(&stream, json!({"ok":true}))
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct Ack {
    stream: String,
    seq: u64,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
struct Older {
    stream: String,
    conversation_id: String,
    before: String,
    page: Option<String>,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
struct Body {
    stream: String,
    message_id: String,
    rev: String,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
struct Patch {
    stream: String,
    change_id: String,
    rev: String,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
struct Draft {
    stream: String,
    conversation_id: String,
    base: Option<String>,
    text: String,
    aside: Option<String>,
}

#[tauri::command]
async fn workspace_ack<R: Runtime>(window: WebviewWindow<R>, ask: Ack) -> Value {
    if !window.url().is_ok_and(|url| permitted(&url)) {
        return error(&ask.stream, "stale");
    }
    let host = window.state::<Host>();
    if host.ack(window.label(), &ask.stream, ask.seq) {
        return reply(&ask.stream, json!({"ok":true}));
    }
    let Some(work) = host.current() else {
        return error(&ask.stream, "stale");
    };
    work.ack(window.label(), &ask.stream, ask.seq)
}

async fn blocking<R: Runtime>(
    window: WebviewWindow<R>,
    id: String,
    action: impl FnOnce(Workspace, &str, &str) -> Value + Send + 'static,
) -> Value {
    let Some(work) = workspace(&window) else {
        return error(&id, "storage");
    };
    let name = window.label().to_owned();
    let stream = id.clone();
    tauri::async_runtime::spawn_blocking(move || action(work, &name, &stream))
        .await
        .unwrap_or_else(|_| error(&id, "storage"))
}

#[tauri::command]
async fn workspace_older<R: Runtime>(window: WebviewWindow<R>, ask: Older) -> Value {
    blocking(window, ask.stream, move |work, name, id| {
        work.read(
            name,
            id,
            Query::Older {
                conversation: ask.conversation_id,
                before: ask.before,
                page: ask.page,
            },
        )
    })
    .await
}

#[tauri::command]
async fn workspace_body<R: Runtime>(window: WebviewWindow<R>, ask: Body) -> Value {
    blocking(window, ask.stream, move |work, name, id| {
        work.read(
            name,
            id,
            Query::Body {
                id: ask.message_id,
                rev: ask.rev,
            },
        )
    })
    .await
}

#[tauri::command]
async fn workspace_patch<R: Runtime>(window: WebviewWindow<R>, ask: Patch) -> Value {
    blocking(window, ask.stream, move |work, name, id| {
        work.read(
            name,
            id,
            Query::Patch {
                id: ask.change_id,
                rev: ask.rev,
            },
        )
    })
    .await
}

#[tauri::command]
async fn workspace_draft<R: Runtime>(window: WebviewWindow<R>, ask: Draft) -> Value {
    blocking(window, ask.stream, move |work, name, id| {
        work.draft(name, id, ask.conversation_id, ask.base, ask.text, ask.aside)
    })
    .await
}

#[tauri::command]
async fn workspace_answer<R: Runtime>(window: WebviewWindow<R>, ask: Ask) -> Value {
    let Some(work) = workspace(&window) else {
        return error(&ask.stream, "stale");
    };
    let stream = ask.stream.clone();
    // Consult the native window at invocation, before handing off the wait.
    let focused = window.is_focused().unwrap_or(false);
    let pending = match work.queue_answer(window.label(), ask, focused) {
        Err(refusal) => return refusal,
        Ok(pending) => pending,
    };
    tauri::async_runtime::spawn_blocking(move || pending.wait())
        .await
        .unwrap_or_else(|_| error(&stream, "unknown"))
}

/// Register the preview boundary on the app's own builder. The app supplies
/// its capabilities, CSP, navigation policy, local assets and window labels.
pub fn register<R: Runtime>(builder: Builder<R>) -> Builder<R> {
    builder
        .manage(Host::default())
        .on_window_event(|window, event| {
            if matches!(event, WindowEvent::Destroyed) {
                window.state::<Host>().cancel_wait(window.label());
                if let Some(work) = window.state::<Host>().current() {
                    work.lock().windows.remove(window.label());
                }
            }
        })
        .invoke_handler(tauri::generate_handler![
            workspace_subscribe,
            workspace_ack,
            workspace_older,
            workspace_body,
            workspace_patch,
            workspace_draft,
            workspace_answer
        ])
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn origin_must_be_local() {
        for url in [
            "https://localhost",
            "tauri://localhost.example",
            "http://localhost:1421",
            "https://example.com",
            "tauri://user@localhost",
            "file:///tmp/index.html",
        ] {
            assert!(!permitted(&url.parse().unwrap()));
        }
        assert!(permitted(&"tauri://localhost/index.html".parse().unwrap()));
        assert_eq!(
            permitted(&"http://localhost:1420/".parse().unwrap()),
            cfg!(debug_assertions)
        );
    }
}
