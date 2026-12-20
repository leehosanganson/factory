mod alerts;
mod links;
mod policy;
mod remote;
mod servers;

use servers::{Server, Servers};
use tauri::{
    menu::{CheckMenuItem, MenuBuilder, MenuItem, Submenu, SubmenuBuilder},
    tray::TrayIconBuilder,
    AppHandle, Manager, WebviewUrl, WebviewWindowBuilder, WindowBuilder, WindowEvent,
};
use tauri_plugin_autostart::ManagerExt;

fn argument(args: &[String]) -> Option<links::Link> {
    match args {
        [_, raw] => links::deep(raw),
        _ => None,
    }
}

fn incoming(app: &AppHandle, link: links::Link) {
    links::PENDING.lock().unwrap().replace(link);
    if let Some(form) = app.get_webview_window("connect") {
        let dashboard = app.get_window("dashboard").unwrap();
        let _ = dashboard.hide();
        remote::clear(&dashboard);
        show(&app.get_window("connect").unwrap());
        let _ = form.eval("window.receiveLink?.()");
    }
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
fn connect(
    app: AppHandle,
    address: String,
    id: Option<u64>,
    notifications: bool,
) -> Result<(), &'static str> {
    let _guard = PROFILE_CHANGE
        .try_lock()
        .map_err(|_| "Profile removal in progress. Retry shortly.")?;
    let url = policy::server(&address).ok_or("Invalid server address.")?;
    if url.origin().ascii_serialization() != address {
        return Err("Confirm the full server address.");
    }
    // Only a previously confirmed server may reconnect in the tray.
    if (id.is_some() || !autostart())
        && !app
            .get_window("connect")
            .unwrap()
            .is_visible()
            .unwrap_or(false)
    {
        return Err("Connection paused.");
    }
    let mut servers = registry(&app)?;
    let token = match id {
        Some(id) => links::PENDING.lock().unwrap().take(id, &address)?,
        None if servers.contains(&address)
            && links::PENDING.lock().unwrap().preview().is_none() =>
        {
            None
        }
        None => return Err("Confirm the full server address."),
    };
    servers
        .remember(&address, notifications)
        .map_err(|_| "Could not remember this server.")?;
    update_menu(&app, &servers.entries).map_err(|_| "Could not update the tray.")?;
    remote::load(
        app.get_window("dashboard").unwrap(),
        url,
        token,
        servers.entries[0].notifications,
    );
    Ok(())
}

fn show(window: &tauri::Window) {
    let _ = window.unminimize();
    let _ = window.show();
    let _ = window.set_focus();
}

fn switch(app: &AppHandle, origin: Option<&str>) {
    let dashboard = app.get_window("dashboard").unwrap();
    let _ = dashboard.hide();
    remote::clear(&dashboard);
    let form = app.get_webview_window("connect").unwrap();
    show(&app.get_window("connect").unwrap());
    let _ = form.eval(format!(
        "switchServer({})",
        serde_json::to_string(&origin).unwrap()
    ));
}

const AUTOSTART: &str = "--autostart";

fn autostart() -> bool {
    std::env::args().skip(1).eq([AUTOSTART])
}

fn main() {
    // Use the deep-link plugin's bundle registration, but consume OS deliveries
    // directly: its runtime caches the last URL and broadcasts it to webviews.
    if let Some(link) = argument(&std::env::args().collect::<Vec<_>>()) {
        links::PENDING.lock().unwrap().replace(link);
    }
    tauri::Builder::default()
        .plugin(tauri_plugin_single_instance::init(|app, args, _| {
            if args.iter().skip(1).map(String::as_str).eq([AUTOSTART]) {
                return;
            }
            let handle = app.clone();
            let link = argument(&args);
            let _ = app.run_on_main_thread(move || {
                if let Some(link) = link {
                    incoming(&handle, link);
                } else if let Some(window) = handle.get_window(if remote::ready() {
                    "dashboard"
                } else {
                    "connect"
                }) {
                    show(&window);
                }
            });
        }))
        .plugin(tauri_plugin_notification::init())
        .plugin(
            tauri_plugin_autostart::Builder::new()
                .arg(AUTOSTART)
                .build(),
        )
        .invoke_handler(tauri::generate_handler![
            links::normalize,
            links::cancel,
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
            alerts::listen(app.handle())?;
            let notifications = CheckMenuItem::with_id(
                app,
                "notifications",
                "Notifications",
                false,
                false,
                None::<&str>,
            )?;
            let login = CheckMenuItem::with_id(
                app,
                "login",
                "Start at login",
                true,
                app.autolaunch().is_enabled().unwrap_or(false),
                None::<&str>,
            )?;
            let menu = MenuBuilder::new(app)
                .text("show", "Show Factory")
                .item(&servers)
                .item(&notifications)
                .item(&login)
                .separator()
                .text("quit", "Quit Factory")
                .build()?;
            app.manage(servers);
            app.manage(alerts::Toggle(notifications));
            WebviewWindowBuilder::new(app, "connect", WebviewUrl::App("index.html".into()))
                .title("Factory Desktop")
                .visible(!autostart())
                .inner_size(480., 390.)
                .min_inner_size(360., 360.)
                .on_navigation(|url| url.scheme() == "tauri" && url.host_str() == Some("localhost"))
                .on_new_window(|_, _| tauri::webview::NewWindowResponse::Deny)
                .build()?;
            TrayIconBuilder::with_id("factory")
                .icon(app.default_window_icon().unwrap().clone())
                .menu(&menu)
                .on_menu_event(move |app, event| match event.id().as_ref() {
                    "show" => show(
                        &app.get_window(if remote::ready() {
                            "dashboard"
                        } else {
                            "connect"
                        })
                        .unwrap(),
                    ),
                    "change" => switch(app, None),
                    "notifications" => alerts::toggle(app),
                    "login" => {
                        let startup = app.autolaunch();
                        let _ = if login.is_checked().unwrap_or(false) {
                            startup.enable()
                        } else {
                            startup.disable()
                        };
                        let _ = login.set_checked(startup.is_enabled().unwrap_or(false));
                    }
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
            if window.label() == "dashboard" && matches!(event, WindowEvent::Focused(true)) {
                alerts::focused(window);
            }
            if let WindowEvent::CloseRequested { api, .. } = event {
                api.prevent_close();
                let _ = window.hide();
            }
        })
        .build(tauri::generate_context!())
        .expect("could not start Factory Desktop")
        .run(|_app, _event| {
            #[cfg(target_os = "macos")]
            if let tauri::RunEvent::Opened { urls } = _event {
                if let [url] = urls.as_slice() {
                    if let Some(link) = links::deep(url.as_str()) {
                        incoming(_app, link);
                    }
                }
            }
        });
}
