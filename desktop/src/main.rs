mod policy;
mod remote;

use std::{fs, sync::mpsc, time::Duration};
use tauri::{
    menu::MenuBuilder, tray::TrayIconBuilder, AppHandle, Manager, WebviewUrl, WebviewWindowBuilder,
    WindowBuilder, WindowEvent,
};

#[tauri::command]
fn normalize(address: String) -> Option<String> {
    policy::server(&address).map(|url| url.origin().ascii_serialization())
}

#[tauri::command]
fn last_server(app: AppHandle) -> Option<String> {
    let dir = app.path().app_config_dir().ok()?;
    normalize(fs::read_to_string(dir.join("server")).ok()?)
}

#[tauri::command]
async fn connect(app: AppHandle, address: String) -> Result<(), &'static str> {
    let url = policy::server(&address).ok_or("Invalid server address.")?;
    if url.origin().ascii_serialization() != address {
        return Err("Confirm the full server address.");
    }
    let dir = app
        .path()
        .app_config_dir()
        .map_err(|_| "No config directory.")?;
    fs::create_dir_all(&dir)
        .and_then(|_| fs::write(dir.join("server"), &address))
        .map_err(|_| "Could not remember this server.")?;

    let (tx, rx) = mpsc::channel();
    let window = app.get_window("dashboard").unwrap();
    let parent = window.clone();
    app.run_on_main_thread(move || remote::load(parent, url, tx))
        .map_err(|_| "Could not start the dashboard.")?;
    let loaded =
        tauri::async_runtime::spawn_blocking(move || rx.recv_timeout(Duration::from_secs(20)))
            .await;
    if !matches!(loaded, Ok(Ok(true))) {
        let _ = app.run_on_main_thread(remote::clear);
        return Err("Check the address, network and server certificate.");
    }
    let form = app.get_window("connect").unwrap();
    app.run_on_main_thread(move || {
        remote::mark_ready();
        if form.is_visible().unwrap_or(false) {
            let _ = form.hide();
            show(&window);
        }
    })
    .map_err(|_| "Could not show the dashboard.")
}

fn show(window: &tauri::Window) {
    let _ = window.unminimize();
    let _ = window.show();
    let _ = window.set_focus();
}

fn main() {
    tauri::Builder::default()
        .invoke_handler(tauri::generate_handler![normalize, last_server, connect])
        .setup(|app| {
            WindowBuilder::new(app, "dashboard")
                .title("Factory")
                .inner_size(1120., 760.)
                .visible(false)
                .build()?;
            WebviewWindowBuilder::new(app, "connect", WebviewUrl::App("index.html".into()))
                .title("Factory Desktop")
                .inner_size(480., 390.)
                .min_inner_size(360., 360.)
                .on_navigation(|url| url.scheme() == "tauri" && url.host_str() == Some("localhost"))
                .on_new_window(|_, _| tauri::webview::NewWindowResponse::Deny)
                .build()?;
            let menu = MenuBuilder::new(app)
                .text("show", "Show Factory")
                .text("change", "Change server")
                .separator()
                .text("quit", "Quit Factory")
                .build()?;
            TrayIconBuilder::new()
                .icon(app.default_window_icon().unwrap().clone())
                .menu(&menu)
                .on_menu_event(|app, event| match event.id().as_ref() {
                    "show" => show(
                        &app.get_window(if remote::ready() {
                            "dashboard"
                        } else {
                            "connect"
                        })
                        .unwrap(),
                    ),
                    "change" if remote::ready() => {
                        let _ = app.get_window("dashboard").unwrap().hide();
                        remote::clear();
                        show(&app.get_window("connect").unwrap());
                    }
                    "quit" => app.exit(0),
                    _ => {}
                })
                .build(app)?;
            Ok(())
        })
        .on_window_event(|window, event| {
            if let WindowEvent::CloseRequested { api, .. } = event {
                api.prevent_close();
                let _ = window.hide();
            }
        })
        .run(tauri::generate_context!())
        .expect("could not start Factory Desktop");
}
