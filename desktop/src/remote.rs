use crate::policy::{route, Route};
use std::{
    cell::{Cell, RefCell},
    sync::mpsc::Sender,
};
use tauri::{Url, Window};
use wry::{NewWindowResponse, PageLoadEvent, PermissionResponse, WebView, WebViewBuilder};

// WebKit objects belong to the UI thread. The dashboard uses Wry directly,
// without Tauri's initialization scripts, protocol handlers or IPC bridge.
thread_local! {
    static READY: Cell<bool> = const { Cell::new(false) };
    static VIEW: RefCell<Option<WebView>> = const { RefCell::new(None) };
}

pub fn clear() {
    READY.set(false);
    VIEW.with_borrow_mut(|view| *view = None);
}

pub fn ready() -> bool {
    READY.get()
}

pub fn mark_ready() {
    READY.set(true);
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

pub fn load(window: Window, server: Url, result: Sender<bool>) {
    if build(window, server, result.clone()).is_err() {
        let _ = result.send(false);
    }
}

fn build(
    window: Window,
    server: Url,
    result: Sender<bool>,
) -> Result<(), Box<dyn std::error::Error>> {
    let navigation = server.clone();
    let popup = server.clone();
    let committed = server.clone();
    let loaded = result.clone();
    let builder = WebViewBuilder::new()
        .with_incognito(true)
        .with_devtools(false)
        .with_permission_handler(|_| PermissionResponse::Deny)
        .with_download_started_handler(|_, _| false)
        .with_navigation_handler(move |raw| navigate(&navigation, &raw))
        .with_new_window_req_handler(move |raw, _| {
            // Reuse this restricted view instead of creating an unrestricted child.
            if navigate(&popup, &raw) {
                VIEW.with_borrow(|view| {
                    if let Some(view) = view {
                        let _ = view.load_url(&raw);
                    }
                });
            }
            NewWindowResponse::Deny
        })
        .with_on_page_load_handler(move |event, raw| {
            // On WebKit, Started means the main frame committed a response.
            if matches!(event, PageLoadEvent::Started) {
                let _ = loaded.send(route(&committed, &raw) == Route::Dashboard);
            }
        });
    #[cfg(target_os = "macos")]
    let view = builder.build(&window)?;
    #[cfg(target_os = "linux")]
    let view = {
        use gtk::prelude::{BoxExt, ContainerExt};
        use webkit2gtk::{
            glib::prelude::Cast, PolicyDecisionExt, ResponsePolicyDecision,
            ResponsePolicyDecisionExt, URIResponseExt, WebViewExt,
        };
        use wry::{WebViewBuilderExtUnix, WebViewExtUnix};
        let container = window.default_vbox()?;
        // Tauri reserves an expanding child for its own webviews, even in a bare window.
        for child in container.children() {
            container.set_child_expand(&child, false);
        }
        let view = builder.build_gtk(&container)?;
        let failed = result.clone();
        view.webview().connect_load_failed(move |_, _, _, _| {
            let _ = failed.send(false);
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
                    let _ = result.send(false);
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
    window.set_title(&format!(
        "{title} — {}",
        server.origin().ascii_serialization()
    ))?;
    view.load_url(server.as_str())?;
    VIEW.with_borrow_mut(|slot| *slot = Some(view));
    Ok(())
}
