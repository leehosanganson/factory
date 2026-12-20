fn main() {
    println!("cargo:rerun-if-changed=ui");
    let manifest = tauri_build::AppManifest::new().commands(&[
        "normalize",
        "cancel",
        "saved_servers",
        "remove_server",
        "connect",
    ]);
    tauri_build::try_build(tauri_build::Attributes::new().app_manifest(manifest)).unwrap();
}
