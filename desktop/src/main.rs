mod policy;
mod remote;
mod servers;

use servers::{Server, Servers};
use tauri::{
    menu::{MenuBuilder, MenuItem, Submenu, SubmenuBuilder},
    tray::TrayIconBuilder,
    AppHandle, Manager, WebviewUrl, WebviewWindowBuilder, WindowBuilder, WindowEvent,
};

#[tauri::command]
fn normalize(address: String) -> Option<String> {
    policy::server(&address).map(|url| url.origin().ascii_serialization())
}

fn registry(app: &AppHandle) -> Result<Servers, &'static str> {
    let dir = app
        .path()
        .app_config_dir()
        .map_err(|_| "No config directory.")?;
    Servers::open(dir).map_err(|_| "Could not read saved servers.")
}

fn update_menu(app: &AppHandle, entries: &[Server]) -> tauri::Result<()> {
    // Linux tray menus cannot be replaced. Update the submenu in place.
    let menu = app.state::<Submenu<tauri::Wry>>();
    while menu.items()?.len() > 1 {
        menu.remove_at(1)?;
    }
    for entry in entries {
        menu.append(&MenuItem::with_id(
            app,
            &entry.origin,
            &entry.origin,
            true,
            None::<&str>,
        )?)?;
    }
    Ok(())
}

#[tauri::command]
fn saved_servers(app: AppHandle) -> Result<Vec<Server>, &'static str> {
    let servers = registry(&app)?;
    update_menu(&app, &servers.entries).map_err(|_| "Could not update the tray.")?;
    Ok(servers.entries)
}

// A tray selection must not reopen a profile during asynchronous removal.
static PROFILE_CHANGE: tauri::async_runtime::Mutex<()> = tauri::async_runtime::Mutex::const_new(());

#[tauri::command]
async fn remove_server(app: AppHandle, address: String) -> Result<(), &'static str> {
    let _guard = PROFILE_CHANGE.lock().await;
    let mut servers = registry(&app)?;
    if !servers.contains(&address) {
        return Ok(());
    }
    #[cfg(target_os = "macos")]
    if objc2::available!(macos = 14.0) {
        use wry::WebViewExtDarwin;
        let id = remote::store_id(&address);
        let (tx, rx) = std::sync::mpsc::channel();
        app.run_on_main_thread(move || {
            wry::WebView::remove_data_store(&id, move |result| {
                let _ = tx.send(result);
            });
        })
        .map_err(|_| "Could not start profile removal.")?;
        let result = tauri::async_runtime::spawn_blocking(move || rx.recv()).await;
        if !matches!(result, Ok(Ok(Ok(())))) {
            return Err("Could not delete the profile. Close the server and retry.");
        }
    }
    servers
        .remove(&address)
        .map_err(|_| "Could not remove this server.")
}

#[tauri::command]
fn connect(app: AppHandle, address: String) -> Result<(), &'static str> {
    let _guard = PROFILE_CHANGE
        .try_lock()
        .map_err(|_| "Profile removal in progress. Retry shortly.")?;
    let url = policy::server(&address).ok_or("Invalid server address.")?;
    if url.origin().ascii_serialization() != address {
        return Err("Confirm the full server address.");
    }
    if !app
        .get_window("connect")
        .unwrap()
        .is_visible()
        .unwrap_or(false)
    {
        return Err("Connection paused.");
    }
    let mut servers = registry(&app)?;
    servers
        .remember(&address)
        .map_err(|_| "Could not remember this server.")?;
    update_menu(&app, &servers.entries).map_err(|_| "Could not update the tray.")?;
    remote::load(app.get_window("dashboard").unwrap(), url);
    Ok(())
}

fn show(window: &tauri::Window) {
    let _ = window.unminimize();
    let _ = window.show();
    let _ = window.set_focus();
}

fn switch(app: &AppHandle, origin: Option<&str>) {
    let _ = app.get_window("dashboard").unwrap().hide();
    remote::clear();
    let form = app.get_webview_window("connect").unwrap();
    show(&app.get_window("connect").unwrap());
    let _ = form.eval(format!(
        "switchServer({})",
        serde_json::to_string(&origin).unwrap()
    ));
}

fn main() {
    tauri::Builder::default()
        .invoke_handler(tauri::generate_handler![
            normalize,
            saved_servers,
            remove_server,
            connect
        ])
        .setup(|app| {
            WindowBuilder::new(app, "dashboard")
                .title("Factory")
                .inner_size(1120., 760.)
                .visible(false)
                .build()?;
            let servers = SubmenuBuilder::new(app, "Switch server")
                .text("change", "Manage servers")
                .build()?;
            let menu = MenuBuilder::new(app)
                .text("show", "Show Factory")
                .item(&servers)
                .separator()
                .text("quit", "Quit Factory")
                .build()?;
            app.manage(servers);
            WebviewWindowBuilder::new(app, "connect", WebviewUrl::App("index.html".into()))
                .title("Factory Desktop")
                .inner_size(480., 390.)
                .min_inner_size(360., 360.)
                .on_navigation(|url| url.scheme() == "tauri" && url.host_str() == Some("localhost"))
                .on_new_window(|_, _| tauri::webview::NewWindowResponse::Deny)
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
                    "change" => switch(app, None),
                    "quit" => app.exit(0),
                    id if registry(app).is_ok_and(|servers| servers.contains(id)) => {
                        switch(app, Some(id))
                    }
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
