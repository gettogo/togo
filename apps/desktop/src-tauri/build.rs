// Only the seven workspace calls exist for the window. Naming them here makes
// every app command go through the capability check, local origin included.
fn main() {
    let manifest = tauri_build::AppManifest::new().commands(&[
        "workspace_subscribe",
        "workspace_ack",
        "workspace_older",
        "workspace_body",
        "workspace_patch",
        "workspace_draft",
        "workspace_answer",
    ]);
    tauri_build::try_build(tauri_build::Attributes::new().app_manifest(manifest))
        .expect("tauri build step");
}
