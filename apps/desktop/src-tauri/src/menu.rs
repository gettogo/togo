//! The Mac menu. Items the page acts on reach it as DOM events with fixed
//! names (`togo:find`, `togo:split`, `togo:focus`) on the focused window,
//! so the page needs no bridge permission to hear them.

use crate::{closing, windows};
use tauri::{
    menu::{AboutMetadata, Menu, MenuEvent, MenuItem, PredefinedMenuItem, Submenu},
    AppHandle, Runtime,
};

/// Menu IDs that become page events, and nothing else.
pub const PAGE_EVENTS: [&str; 3] = ["find", "split", "focus"];
const NEW_WINDOW: &str = "new-window";
const QUIT: &str = "quit";

pub fn build<R: Runtime>(app: &AppHandle<R>) -> tauri::Result<Menu<R>> {
    let info = app.package_info();
    let about = AboutMetadata {
        name: Some(info.name.clone()),
        version: Some(info.version.to_string()),
        ..Default::default()
    };
    let sep = || PredefinedMenuItem::separator(app);
    let item =
        |id: &str, text: &str, keys: Option<&str>| MenuItem::with_id(app, id, text, true, keys);

    let app_menu = Submenu::with_items(
        app,
        &info.name,
        true,
        &[
            &PredefinedMenuItem::about(app, Some("About Togo Preview"), Some(about))?,
            &sep()?,
            &PredefinedMenuItem::services(app, None)?,
            &sep()?,
            &PredefinedMenuItem::hide(app, None)?,
            &PredefinedMenuItem::hide_others(app, None)?,
            &PredefinedMenuItem::show_all(app, None)?,
            &sep()?,
            // Our own Quit, so drafts get their two seconds.
            &item(QUIT, "Quit Togo Preview", Some("CmdOrCtrl+Q"))?,
        ],
    )?;
    let file = Submenu::with_items(
        app,
        "File",
        true,
        &[
            &item(NEW_WINDOW, "New Window", Some("CmdOrCtrl+N"))?,
            &sep()?,
            &PredefinedMenuItem::close_window(app, None)?,
        ],
    )?;
    let edit = Submenu::with_items(
        app,
        "Edit",
        true,
        &[
            &PredefinedMenuItem::undo(app, None)?,
            &PredefinedMenuItem::redo(app, None)?,
            &sep()?,
            &PredefinedMenuItem::cut(app, None)?,
            &PredefinedMenuItem::copy(app, None)?,
            &PredefinedMenuItem::paste(app, None)?,
            &PredefinedMenuItem::select_all(app, None)?,
            &sep()?,
            &item("find", "Find…", Some("CmdOrCtrl+F"))?,
        ],
    )?;
    let view = Submenu::with_items(
        app,
        "View",
        true,
        &[
            &item("split", "Split", None)?,
            &item("focus", "Focus", None)?,
            &sep()?,
            &PredefinedMenuItem::fullscreen(app, None)?,
        ],
    )?;
    let window = Submenu::with_items(
        app,
        "Window",
        true,
        &[
            &PredefinedMenuItem::minimize(app, None)?,
            &PredefinedMenuItem::maximize(app, Some("Zoom"))?,
            &sep()?,
            &PredefinedMenuItem::bring_all_to_front(app, None)?,
        ],
    )?;
    #[cfg(target_os = "macos")]
    window.set_as_windows_menu_for_nsapp()?;
    Menu::with_items(app, &[&app_menu, &file, &edit, &view, &window])
}

pub fn handle<R: Runtime>(app: &AppHandle<R>, event: MenuEvent) {
    let id = event.id().as_ref();
    match id {
        NEW_WINDOW => {
            let _ = windows::open_another(app);
        }
        QUIT => {
            closing::quit(app.clone(), false, crate::end);
        }
        _ => {
            if let (Some(name), Some(window)) =
                (PAGE_EVENTS.iter().find(|n| **n == id), windows::front(app))
            {
                let _ = window.eval(script(name));
            }
        }
    }
}

/// The script for one page event. Only names from PAGE_EVENTS get here.
pub fn script(name: &str) -> String {
    format!("window.dispatchEvent(new CustomEvent('togo:{name}'))")
}
