use super::{error, reads::Query, reply, window::Signal, Workspace};
use serde::Deserialize;
use serde_json::{json, Value};
use std::{env, path::Path, sync::OnceLock, thread};
use tauri::{ipc::Channel, Builder, Manager, Runtime, WebviewWindow, WindowEvent};

#[derive(Default)]
struct Host(OnceLock<Option<Workspace>>);

fn permitted(url: &tauri::Url) -> bool {
    if url.host_str() != Some("localhost") || !url.username().is_empty() || url.password().is_some()
    {
        return false;
    }
    match (url.scheme(), url.port()) {
        ("tauri", None) => true,
        ("http", Some(1420)) => cfg!(debug_assertions),
        _ => false,
    }
}

fn workspace<R: Runtime>(window: &WebviewWindow<R>) -> Option<Workspace> {
    if !permitted(&window.url().ok()?) {
        return None;
    }
    let state = window.state::<Host>();
    state
        .0
        .get_or_init(|| {
            let home = env::var_os("TOGO_PREVIEW_HOME")?;
            let installation = env::var("TOGO_PREVIEW_ID").ok()?;
            Workspace::start(Path::new(&home), &installation).ok()
        })
        .clone()
}

#[tauri::command]
async fn workspace_subscribe<R: Runtime>(
    window: WebviewWindow<R>,
    channel: Channel<Value>,
) -> Value {
    let Some(work) = workspace(&window) else {
        return error("", "storage");
    };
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
struct Draft {
    stream: String,
    conversation_id: String,
    base: Option<String>,
    text: String,
}

#[tauri::command]
async fn workspace_ack<R: Runtime>(window: WebviewWindow<R>, ask: Ack) -> Value {
    let Some(work) = workspace(&window) else {
        return error(&ask.stream, "storage");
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
async fn workspace_draft<R: Runtime>(window: WebviewWindow<R>, ask: Draft) -> Value {
    blocking(window, ask.stream, move |work, name, id| {
        work.draft(name, id, ask.conversation_id, ask.base, ask.text)
    })
    .await
}

/// Register the preview boundary on the app's own builder. The app supplies
/// its capabilities, CSP, navigation policy, local assets and window labels.
pub fn register<R: Runtime>(builder: Builder<R>) -> Builder<R> {
    builder
        .manage(Host::default())
        .on_window_event(|window, event| {
            if matches!(event, WindowEvent::Destroyed) {
                if let Some(Some(work)) = window.state::<Host>().0.get() {
                    work.lock().windows.remove(window.label());
                }
            }
        })
        .invoke_handler(tauri::generate_handler![
            workspace_subscribe,
            workspace_ack,
            workspace_older,
            workspace_body,
            workspace_draft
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
    }
}
