//! Preview windows: built in code so every one gets the same navigation
//! rules, title bar and remembered frame.

use crate::{closing, launch, notice};
use serde::{Deserialize, Serialize};
use std::{
    fs,
    sync::{
        atomic::{AtomicU32, Ordering},
        Mutex,
    },
    thread,
    time::Duration,
};
use tauri::{
    webview::{NewWindowResponse, PageLoadEvent},
    window::Color,
    AppHandle, Manager, Runtime, Theme, Url, WebviewUrl, WebviewWindow, WebviewWindowBuilder,
    WindowEvent,
};

const TITLE: &str = "Togo Preview";
const MIN: (f64, f64) = (760.0, 600.0);
const FIRST: (f64, f64) = (1180.0, 780.0);
const CASCADE: f64 = 24.0;
const FRAME_FILE: &str = "window.json";
// The lights stand on the window's top line, with the list's button and
// the head of the sheet: 8 points of desk, then a 52 point row, so their
// centre belongs 34 points down. y adds to the height of the strip the
// lights are centred in. Seen in the window: y 27 put the centre near 22
// and y 51 near 48, so 38 is the estimate; it has not been seen yet.
#[cfg(target_os = "macos")]
const LIGHTS: (f64, f64) = (18.0, 38.0);
// Matches the page's --desk, so nothing else shows before it paints.
const LIGHT_BG: Color = Color(0xeb, 0xeb, 0xeb, 0xff);
const DARK_BG: Color = Color(0x14, 0x14, 0x14, 0xff);

static NEXT: AtomicU32 = AtomicU32::new(2);

#[derive(Clone, Copy, Serialize, Deserialize, PartialEq, Debug)]
pub struct Frame {
    pub x: f64,
    pub y: f64,
    pub width: f64,
    pub height: f64,
}

/// The last frame a window had, saved when it closes or the app quits.
#[derive(Default)]
pub struct Frames(Mutex<Option<Frame>>);

/// Only the app's own pages may load. In a debug build that is the
/// development server; in a build, the bundled files.
pub fn allowed(url: &Url) -> bool {
    if url.host_str() != Some("localhost") || !url.username().is_empty() || url.password().is_some()
    {
        return false;
    }
    let origin = (url.scheme(), url.port());
    matches!(origin, ("tauri", None))
        || (cfg!(debug_assertions) && matches!(origin, ("http", Some(1420))))
}

fn label<R: Runtime>(app: &AppHandle<R>) -> String {
    if app.get_webview_window("main").is_none() {
        return "main".into();
    }
    loop {
        let label = format!("window-{}", NEXT.fetch_add(1, Ordering::Relaxed));
        if app.get_webview_window(&label).is_none() {
            return label;
        }
    }
}

fn background(theme: Theme) -> Color {
    if theme == Theme::Dark {
        DARK_BG
    } else {
        LIGHT_BG
    }
}

/// Opens a window. The first takes the saved frame; later ones step down
/// from the window in front.
pub fn open<R: Runtime>(app: &AppHandle<R>) -> tauri::Result<WebviewWindow<R>> {
    let label = label(app);
    let frame = match front(app) {
        Some(w) => current(&w).map(|f| Frame {
            x: f.x + CASCADE,
            y: f.y + CASCADE,
            ..f
        }),
        None => saved(app),
    };
    let mut builder = WebviewWindowBuilder::new(app, &label, WebviewUrl::App("index.html".into()))
        .title(TITLE)
        .min_inner_size(MIN.0, MIN.1)
        .visible(false)
        .on_navigation(allowed)
        .on_new_window(|_, _| NewWindowResponse::Deny)
        .on_page_load(|window, payload| {
            if payload.event() == PageLoadEvent::Finished {
                reveal(&window);
            }
        });
    builder = match frame {
        Some(f) => builder.inner_size(f.width, f.height).position(f.x, f.y),
        None => builder.inner_size(FIRST.0, FIRST.1).center(),
    };
    #[cfg(target_os = "macos")]
    {
        builder = builder
            .title_bar_style(tauri::TitleBarStyle::Overlay)
            .hidden_title(true)
            .traffic_light_position(tauri::LogicalPosition::new(LIGHTS.0, LIGHTS.1));
    }
    let window = builder.build()?;
    closing::opened(window.label());
    if let Ok(theme) = window.theme() {
        let _ = window.set_background_color(Some(background(theme)));
    }
    let events = window.clone();
    window.on_window_event(move |event| match event {
        WindowEvent::CloseRequested { api, .. } => {
            api.prevent_close();
            closing::close(&events);
        }
        WindowEvent::Destroyed => closing::gone(events.app_handle(), events.label()),
        WindowEvent::ThemeChanged(theme) => {
            let _ = events.set_background_color(Some(background(*theme)));
        }
        _ => {}
    });
    // Show it anyway if the page never reports a finished load.
    let late = window.clone();
    thread::spawn(move || {
        thread::sleep(Duration::from_secs(2));
        reveal(&late);
    });
    Ok(window)
}

fn reveal<R: Runtime>(window: &WebviewWindow<R>) {
    if window.is_visible().unwrap_or(true) {
        return;
    }
    let _ = window.show();
    let _ = window.set_focus();
    if let Some(problem) = window.state::<launch::Launch>().0 {
        notice::show(window, problem.message());
    }
}

/// The focused window, or any window.
pub fn front<R: Runtime>(app: &AppHandle<R>) -> Option<WebviewWindow<R>> {
    let all = app.webview_windows();
    all.values()
        .find(|w| w.is_focused().unwrap_or(false))
        .or_else(|| all.get("main"))
        .or_else(|| all.values().next())
        .cloned()
}

/// Brings the app forward for a second launch, opening a window if none.
pub fn bring_forward<R: Runtime>(app: &AppHandle<R>) {
    match front(app) {
        Some(window) => {
            let _ = window.unminimize();
            let _ = window.show();
            let _ = window.set_focus();
        }
        None => {
            let _ = open_another(app);
        }
    }
}

/// Opens a window unless a quit is under way; a window opened then would
/// not be waited on.
pub fn open_another<R: Runtime>(app: &AppHandle<R>) -> Option<WebviewWindow<R>> {
    if closing::may_open() {
        open(app).ok()
    } else {
        None
    }
}

fn current<R: Runtime>(window: &WebviewWindow<R>) -> Option<Frame> {
    let scale = window.scale_factor().ok()?;
    let at = window.outer_position().ok()?.to_logical::<f64>(scale);
    let size = window.inner_size().ok()?.to_logical::<f64>(scale);
    Some(Frame {
        x: at.x,
        y: at.y,
        width: size.width,
        height: size.height,
    })
}

/// Records the window's frame before it goes; written to disk on quit and
/// on every close.
pub fn remember<R: Runtime>(window: &WebviewWindow<R>) {
    let Some(frame) = current(window) else { return };
    *window
        .state::<Frames>()
        .0
        .lock()
        .unwrap_or_else(|e| e.into_inner()) = Some(frame);
    let (Some(dir), Ok(text)) = (launch::data_dir(), serde_json::to_vec(&frame)) else {
        return;
    };
    let path = dir.join(FRAME_FILE);
    let temp = dir.join(format!("{FRAME_FILE}.new"));
    let _ = fs::create_dir_all(&dir)
        .and_then(|_| fs::write(&temp, text))
        .and_then(|_| fs::rename(&temp, &path));
}

fn saved<R: Runtime>(app: &AppHandle<R>) -> Option<Frame> {
    let memory = *app
        .state::<Frames>()
        .0
        .lock()
        .unwrap_or_else(|e| e.into_inner());
    let frame = memory.or_else(|| {
        let text = fs::read(launch::data_dir()?.join(FRAME_FILE)).ok()?;
        serde_json::from_slice::<Frame>(&text).ok()
    })?;
    let fits = frame.width.is_finite()
        && frame.height.is_finite()
        && frame.width >= MIN.0
        && frame.height >= MIN.1;
    let visible = app.available_monitors().ok()?.iter().any(|m| {
        let scale = m.scale_factor();
        let at = m.position().to_logical::<f64>(scale);
        let size = m.size().to_logical::<f64>(scale);
        // The title bar must land on a screen, so the window can be reached.
        frame.x + 40.0 < at.x + size.width
            && frame.x + frame.width - 40.0 > at.x
            && frame.y >= at.y
            && frame.y + 30.0 < at.y + size.height
    });
    (fits && visible).then_some(frame)
}
