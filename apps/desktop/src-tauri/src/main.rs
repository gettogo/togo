//! Togo Preview: a read-only desktop window onto a private preview helper.
//! The window gets the five workspace calls and nothing else.

mod closing;
mod launch;
mod menu;
mod notice;
#[cfg(target_os = "macos")]
mod terminate;
mod windows;

#[cfg(test)]
mod acl_tests;
#[cfg(test)]
mod quit_tests;

use tauri::{App, Builder, RunEvent, Runtime};

/// Everything but the context, so tests can build the same app on the
/// mock runtime.
pub fn builder<R: Runtime>(launch: launch::Launch) -> Builder<R> {
    let builder = Builder::<R>::new()
        // A second launch brings this one forward instead of starting.
        .plugin(tauri_plugin_single_instance::init(|app, _, _| {
            windows::bring_forward(app)
        }))
        .manage(launch)
        .manage(windows::Frames::default())
        .menu(menu::build)
        .on_menu_event(menu::handle)
        .setup(|app| {
            #[cfg(target_os = "macos")]
            {
                let handle = app.handle().clone();
                terminate::install(move |system| {
                    closing::quit(handle.clone(), system, |app, go| {
                        let _ = app.run_on_main_thread(move || terminate::finish(go));
                    })
                });
            }
            windows::open(app.handle())?;
            Ok(())
        });
    togo_workspace::register(builder)
}

/// Ends the app after a quit the person did not cancel.
pub fn end<R: Runtime>(app: &tauri::AppHandle<R>, go: bool) {
    if go {
        app.exit(0);
    }
}

pub fn run<R: Runtime>(app: App<R>) {
    app.run(|app, event| match event {
        // The user asked to quit, from the Dock or the system. Once no
        // window is left, nothing waits and the app ends.
        RunEvent::ExitRequested {
            code: None, api, ..
        } if !tauri::Manager::webview_windows(app).is_empty() => {
            api.prevent_exit();
            closing::quit(app.clone(), false, end);
        }
        #[cfg(target_os = "macos")]
        RunEvent::Reopen {
            has_visible_windows: false,
            ..
        } => windows::bring_forward(app),
        _ => {}
    });
}

fn main() {
    let launch = launch::prepare();
    let app = builder::<tauri::Wry>(launch)
        .build(tauri::generate_context!())
        .expect("Togo Preview could not start");
    run(app);
}
