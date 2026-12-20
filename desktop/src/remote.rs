use crate::alerts::Read;
use crate::policy::{route, Route};
use std::{
    cell::{Cell, RefCell},
    sync::mpsc::{self, Receiver, RecvTimeoutError, Sender},
    time::{Duration, Instant},
};
use tauri::{Manager, Url, Window};
use wry::{NewWindowResponse, PageLoadEvent, PermissionResponse, WebView, WebViewBuilder};

// Only the UI thread owns WebKit objects. Ignore queued events from replaced views.
thread_local! {
    static READY: Cell<bool> = const { Cell::new(false) };
    static GENERATION: Cell<u64> = const { Cell::new(0) };
    static VIEW: RefCell<Option<WebView>> = const { RefCell::new(None) };
}

pub fn on_board() -> bool {
    VIEW.with_borrow(|view| {
        view.as_ref()
            .and_then(|v| v.url().ok())
            .and_then(|raw| Url::parse(&raw).ok())
            .is_some_and(|url| {
                matches!(url.path(), "/" | "/ui" | "/ui/")
                    && matches!(url.fragment(), None | Some("" | "workbench"))
            })
    })
}

pub fn open_alert(link: &str) {
    VIEW.with_borrow(|view| {
        if let Some(view) = view {
            let _ = view.load_url(link);
        }
    });
}

pub fn clear(window: &Window) {
    crate::alerts::select(window, None, false);
    GENERATION.set(GENERATION.get() + 1);
    READY.set(false);
    VIEW.take();
}

pub fn ready() -> bool {
    READY.get()
}

enum Load {
    Started,
    Finished,
    Failed,
}

pub fn load(window: Window, server: Url, token: Option<String>, notifications: bool) {
    clear(&window);
    crate::alerts::select(
        &window,
        Some(server.origin().ascii_serialization()),
        notifications,
    );
    let generation = GENERATION.get();
    let (tx, rx) = mpsc::channel();
    if build(&window, server, token, tx.clone(), generation).is_err() {
        let _ = tx.send(Load::Failed);
    }
    tauri::async_runtime::spawn_blocking(move || monitor(window, generation, rx));
}

#[derive(Default)]
struct Backoff(usize);

impl Backoff {
    fn next(&mut self, success: bool) -> Duration {
        const DELAYS: [u64; 5] = [15, 30, 60, 120, 300];
        if success {
            self.0 = 0;
            return Duration::from_secs(DELAYS[0]);
        }
        let delay = DELAYS[self.0];
        self.0 = (self.0 + 1).min(DELAYS.len() - 1);
        Duration::from_secs(delay)
    }
}

#[test]
fn inbox_backoff_caps_and_resets() {
    let mut backoff = Backoff::default();
    for seconds in [15, 30, 60, 120, 300, 300] {
        assert_eq!(backoff.next(false).as_secs(), seconds);
    }
    assert_eq!(backoff.next(true).as_secs(), 15);
    assert_eq!(backoff.next(false).as_secs(), 15);
}

fn monitor(window: Window, generation: u64, events: Receiver<Load>) {
    let mut started = Some(Instant::now());
    let mut backoff = Backoff::default();
    let mut delay = backoff.next(true);
    let mut pending = None;
    loop {
        let event = match started {
            Some(time) => {
                events.recv_timeout(Duration::from_secs(20).saturating_sub(time.elapsed()))
            }
            None => events.recv_timeout(delay),
        };
        let success = match event {
            Err(RecvTimeoutError::Disconnected) => return,
            Ok(Load::Started) => {
                pending = None;
                delay = backoff.next(true);
                started.get_or_insert_with(Instant::now);
                continue;
            }
            Err(RecvTimeoutError::Timeout) if started.is_none() => {
                let dashboard = window.clone();
                let (reply, result) = mpsc::channel();
                let collect = pending.is_some();
                let _ = window.run_on_main_thread(move || {
                    if generation == GENERATION.get() && ready() {
                        VIEW.with_borrow(|view| {
                            if let Some(view) = view {
                                crate::alerts::poll(&dashboard, view, collect, reply);
                            }
                        });
                    }
                });
                // Wait only for a synchronous JS evaluation, never the network.
                let read = result
                    .recv_timeout(Duration::from_secs(2))
                    .unwrap_or(Read::Failed);
                if matches!(read, Read::Pending)
                    && pending.get_or_insert_with(Instant::now).elapsed() < Duration::from_secs(16)
                {
                    delay = Duration::from_millis(250);
                } else {
                    pending = None;
                    delay = backoff.next(matches!(read, Read::Success));
                }
                continue;
            }
            Ok(Load::Finished) => true,
            Ok(Load::Failed) | Err(RecvTimeoutError::Timeout) => false,
        };
        started = None;
        let dashboard = window.clone();
        let _ = window.run_on_main_thread(move || {
            if generation != GENERATION.get() {
                return;
            }
            let form = dashboard.get_webview_window("connect").unwrap();
            if success {
                READY.set(true);
                let _ = form.eval("connected()");
                if form.is_visible().unwrap_or(false) {
                    let _ = form.hide();
                    crate::show(&dashboard);
                }
            } else {
                clear(&dashboard);
                let _ = form.eval("offline()");
                if dashboard.is_visible().unwrap_or(false) {
                    let _ = dashboard.hide();
                    crate::show(&dashboard.get_window("connect").unwrap());
                }
            }
        });
        if !success {
            return;
        }
    }
}

fn navigate(server: &Url, raw: &str) -> bool {
    match route(server, raw) {
        Route::Dashboard => true,
        Route::Browser(url) => {
            let _ = open::that_detached(url.as_str());
            false
        }
        Route::Refuse => false,
    }
}

#[cfg(target_os = "macos")]
pub fn store_id(origin: &str) -> [u8; 16] {
    crate::servers::profile_id(origin)[..16].try_into().unwrap()
}

fn build(
    window: &Window,
    mut server: Url,
    token: Option<String>,
    result: Sender<Load>,
    generation: u64,
) -> Result<(), Box<dyn std::error::Error>> {
    let origin = server.origin().ascii_serialization();
    #[cfg(target_os = "linux")]
    let mut context = {
        use std::os::unix::fs::DirBuilderExt;
        let path = crate::servers::profile(&window.path().app_config_dir()?, &origin);
        std::fs::DirBuilder::new()
            .recursive(true)
            .mode(0o700)
            .create(&path)?;
        wry::WebContext::new(Some(path))
    };
    #[cfg(target_os = "linux")]
    let builder = WebViewBuilder::new_with_web_context(&mut context);
    #[cfg(target_os = "macos")]
    let builder = {
        use wry::WebViewBuilderExtDarwin;
        if objc2::available!(macos = 14.0) {
            WebViewBuilder::new().with_data_store_identifier(store_id(&origin))
        } else {
            WebViewBuilder::new().with_incognito(true)
        }
    };
    // WKWebView can suspend the whole hidden page, including fetch callbacks.
    // The native timer alone cannot keep those running. The tray can enable
    // alerts without rebuilding this view. Wry supports this on macOS 14+ only.
    #[cfg(target_os = "macos")]
    let builder = builder.with_background_throttling(wry::BackgroundThrottlingPolicy::Disabled);
    let navigation = server.clone();
    let popup = server.clone();
    let committed = server.clone();
    let loaded = result.clone();
    #[cfg(target_os = "macos")]
    let pending = result.clone();
    // Direct Wry: no Tauri scripts, protocol handlers or IPC bridge.
    let builder = builder
        .with_devtools(false)
        .with_permission_handler(|_| PermissionResponse::Deny)
        .with_download_started_handler(|_, _| false)
        .with_navigation_handler(move |raw| {
            let allowed = navigate(&navigation, &raw);
            #[cfg(target_os = "macos")]
            if allowed {
                let _ = pending.send(Load::Started);
            }
            allowed
        })
        .with_new_window_req_handler(move |raw, _| {
            if GENERATION.get() == generation && navigate(&popup, &raw) {
                VIEW.with_borrow(|view| {
                    if let Some(view) = view {
                        let _ = view.load_url(&raw);
                    }
                });
            }
            NewWindowResponse::Deny
        })
        .with_on_page_load_handler(move |event, raw| {
            if route(&committed, &raw) != Route::Dashboard {
                let _ = loaded.send(Load::Failed);
            } else if matches!(event, PageLoadEvent::Finished) {
                let _ = loaded.send(Load::Finished);
            }
        });
    #[cfg(target_os = "macos")]
    let view = builder.build(window)?;
    #[cfg(target_os = "linux")]
    let view = {
        use gtk::prelude::{BoxExt, ContainerExt};
        use webkit2gtk::{
            glib::prelude::Cast, LoadEvent, NetworkError, PolicyDecisionExt,
            ResponsePolicyDecision, ResponsePolicyDecisionExt, URIResponseExt, WebViewExt,
        };
        use wry::{WebViewBuilderExtUnix, WebViewExtUnix};
        let container = window.default_vbox()?;
        // Tauri reserves an expanding child for its own webviews, even in a bare window.
        for child in container.children() {
            container.set_child_expand(&child, false);
        }
        let view = builder.build_gtk(&container)?;
        let started = result.clone();
        view.webview().connect_load_changed(move |_, event| {
            if event == LoadEvent::Started {
                let _ = started.send(Load::Started);
            }
        });
        let failed = result.clone();
        view.webview().connect_load_failed(move |_, _, _, error| {
            if !error.matches(NetworkError::Cancelled) {
                let _ = failed.send(Load::Failed);
            }
            true
        });
        let response_origin = server.clone();
        view.webview().connect_decide_policy(move |_, decision, _| {
            if let Some(policy) = decision.downcast_ref::<ResponsePolicyDecision>() {
                if policy.is_main_frame_main_resource()
                    && !policy.response().is_some_and(|response| {
                        response.status_code() < 400
                            && response
                                .uri()
                                .is_some_and(|uri| navigate(&response_origin, &uri))
                    })
                {
                    decision.ignore();
                    let _ = result.send(Load::Failed);
                    return true;
                }
            }
            false
        });
        view
    };
    let title = if server.scheme() == "http" {
        "Factory (development, unencrypted)"
    } else {
        "Factory"
    };
    window.set_title(&format!("{title} — {origin}"))?;
    // Keep the fragment out of the long-lived navigation callbacks above.
    if let Some(token) = token {
        server.set_path("/ui/invite");
        server.set_fragment(Some(&token));
    }
    view.load_url(server.as_str())?;
    VIEW.set(Some(view));
    Ok(())
}
