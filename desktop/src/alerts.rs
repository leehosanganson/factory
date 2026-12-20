use crate::{registry, remote, show, PROFILE_CHANGE};
use serde::Deserialize;
use std::cell::{Cell, RefCell};
use tauri::{menu::CheckMenuItem, AppHandle, Manager, Window, Wry};
use tauri_plugin_notification::NotificationExt;

pub struct Toggle(pub CheckMenuItem<Wry>);

// Like the Wry view, this state belongs to the UI thread. Invalidate both
// pending evaluations and notification clicks on switch, removal or opt-out.
thread_local! {
    static ORIGIN: RefCell<Option<String>> = const { RefCell::new(None) };
    static ENABLED: Cell<bool> = const { Cell::new(false) };
    static EPOCH: Cell<u64> = const { Cell::new(0) };
    static UNREAD: Cell<u8> = const { Cell::new(0) };
}

pub fn select(window: &Window, origin: Option<String>, enabled: bool) {
    EPOCH.set(EPOCH.get() + 1);
    ENABLED.set(enabled);
    let item = &window.state::<Toggle>().0;
    let _ = item.set_enabled(origin.is_some());
    let _ = item.set_checked(enabled);
    ORIGIN.replace(origin);
    badge(window, 0);
}

pub fn toggle(app: &AppHandle) {
    let Some(origin) = ORIGIN.with_borrow(Clone::clone) else {
        return;
    };
    let enabled = !ENABLED.get();
    if PROFILE_CHANGE.try_lock().is_ok_and(|_guard| {
        registry(app).is_ok_and(|mut servers| servers.set_notifications(&origin, enabled).is_ok())
    }) {
        select(&app.get_window("dashboard").unwrap(), Some(origin), enabled);
    } else {
        let _ = app.state::<Toggle>().0.set_checked(!enabled);
    }
}

fn label(count: u8) -> Option<String> {
    match count {
        0 => None,
        1..=99 => Some(count.to_string()),
        _ => Some("99+".into()),
    }
}

fn badge(window: &Window, count: u8) {
    if UNREAD.replace(count) == count {
        return;
    }
    let text = label(count);
    if let Some(tray) = window.app_handle().tray_by_id("factory") {
        // AppIndicator supports a label but not a tooltip.
        let _ = tray.set_title(text.as_deref());
    }
    #[cfg(target_os = "macos")]
    let _ = window.set_badge_label(text);
}

pub fn focused(window: &Window) -> bool {
    let board = remote::on_board()
        && window.is_visible().unwrap_or(false)
        && window.is_focused().unwrap_or(false);
    if board {
        badge(window, 0);
    }
    board
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct Event {
    status: String,
    link: String,
}

// Only a canonical dashboard request link, never a general navigation URL.
fn valid_link(origin: &str, link: &str) -> bool {
    link.strip_prefix(origin)
        .and_then(|s| s.strip_prefix("/ui/#request/"))
        .is_some_and(|id| {
            !id.is_empty()
                && id.len() <= 128
                && id
                    .bytes()
                    .all(|b| b.is_ascii_alphanumeric() || matches!(b, b'-' | b'_'))
        })
}

fn events(origin: &str, raw: &str) -> Option<Vec<Event>> {
    if raw.len() > 32768 {
        return None;
    }
    let mut entries: Vec<Event> = serde_json::from_str(raw).ok()?;
    if entries.len() > 100 {
        return None;
    }
    for entry in &mut entries {
        if entry.status.len() > 32 || !valid_link(origin, &entry.link) {
            return None;
        }
        entry.status.retain(|c| !c.is_control());
        if !matches!(entry.status.as_str(), "done" | "needs_answer") {
            return None;
        }
    }
    Some(entries)
}

pub enum Read {
    Pending,
    Success,
    Failed,
}

pub fn poll(
    window: &Window,
    view: &wry::WebView,
    collect: bool,
    reply: std::sync::mpsc::Sender<Read>,
) {
    let Some(origin) = ORIGIN.with_borrow(Clone::clone).filter(|_| ENABLED.get()) else {
        let _ = reply.send(Read::Success);
        return;
    };
    let epoch = EPOCH.get();
    let script = format!(
        "{}({}, {epoch}, {collect})",
        include_str!("inbox.js"),
        serde_json::to_string(&origin).unwrap()
    );
    let dashboard = window.clone();
    let _ = view.evaluate_script_with_callback(&script, move |result| {
        if epoch != EPOCH.get() || result.len() > 65536 {
            return;
        }
        let Ok(raw) = serde_json::from_str::<String>(&result) else {
            return;
        };
        if raw == "pending" {
            let _ = reply.send(Read::Pending);
            return;
        }
        if raw == "skip" {
            let _ = reply.send(Read::Success);
            return;
        }
        let Some(entries) = events(&origin, &raw) else {
            let _ = reply.send(Read::Failed);
            return;
        };
        if reply.send(Read::Success).is_err() {
            return;
        }
        let board = focused(&dashboard);
        let Some(latest) = entries.first() else {
            return;
        };
        if !board {
            badge(&dashboard, UNREAD.get().saturating_add(entries.len() as u8));
        }
        // One banner per poll. No remote text, markup or question on the lock screen.
        let body = if entries.len() > 1 {
            format!("{} new request updates", entries.len())
        } else if latest.status == "needs_answer" {
            "A request needs your answer".into()
        } else {
            "A request is finished".into()
        };
        let _ = dashboard
            .notification()
            .builder()
            .title("Factory")
            .body(body)
            .extra("epoch", epoch)
            .extra("link", &latest.link)
            .show();
    });
}

fn current_click(epoch: u64, current: u64, origin: Option<&str>, link: &str) -> bool {
    epoch == current && origin.is_some_and(|s| valid_link(s, link))
}

pub fn listen(app: &AppHandle) -> tauri_plugin_notification::Result<()> {
    let window = app.get_window("dashboard").unwrap();
    app.notification().on_action(move |action| {
        let Some(note) = action.notification() else {
            return;
        };
        let Some(epoch) = note.extra().get("epoch").and_then(|v| v.as_u64()) else {
            return;
        };
        let Some(link) = note.extra().get("link").and_then(|v| v.as_str()) else {
            return;
        };
        let link = link.to_string();
        let dashboard = window.clone();
        let _ = window.run_on_main_thread(move || {
            if ENABLED.get()
                && remote::ready()
                && ORIGIN.with_borrow(|origin| {
                    current_click(epoch, EPOCH.get(), origin.as_deref(), &link)
                })
            {
                badge(&dashboard, 0);
                show(&dashboard);
                remote::open_alert(&link);
            }
        });
    })
}

#[cfg(test)]
mod tests {
    use super::*;
    const ORIGIN: &str = "https://example.org";

    #[test]
    fn accepts_only_same_origin_request_links() {
        assert!(valid_link(ORIGIN, "https://example.org/ui/#request/t-1_2"));
        for link in [
            "https://example.org.evil/ui/#request/t",
            "https://example.org@evil/ui/#request/t",
            "https://example.org:8443/ui/#request/t",
            "http://example.org/ui/#request/t",
            "javascript:alert(1)",
            "/ui/#request/t",
            "https://example.org/ui/invite#secret",
            "https://example.org/ui/#request/",
            "https://example.org/ui/#request/t\n",
            "https://example.org/ui/#request/%2f",
        ] {
            assert!(!valid_link(ORIGIN, link));
        }
        assert!(!valid_link(
            ORIGIN,
            &format!("{ORIGIN}/ui/#request/{}", "a".repeat(129))
        ));
    }

    #[test]
    fn strips_controls_and_rejects_extra_or_oversized_data() {
        let raw = r#"[{"status":"do\u0000ne\n","link":"https://example.org/ui/#request/abc"}]"#;
        assert_eq!(events(ORIGIN, raw).unwrap()[0].status, "done");
        assert!(events(ORIGIN, &raw.replace("do", &"x".repeat(33))).is_none());
        assert!(events(ORIGIN, &raw.replace("{", r#"{"cmd":1,"#)).is_none());
        assert!(events(ORIGIN, &raw.replace("do", "unknown")).is_none());
        assert!(events(ORIGIN, &format!("{}[]", " ".repeat(32768))).is_none());
    }

    #[test]
    fn clicks_expire_on_epoch_or_origin_change() {
        let link = "https://example.org/ui/#request/t";
        assert!(current_click(1, 1, Some(ORIGIN), link));
        assert!(!current_click(1, 2, Some(ORIGIN), link));
        assert!(!current_click(1, 1, Some("https://other.org"), link));
        assert!(!current_click(1, 1, None, link));
    }

    #[test]
    fn badge_clears_and_caps() {
        assert_eq!(label(0), None);
        assert_eq!(label(99).as_deref(), Some("99"));
        assert_eq!(label(100).as_deref(), Some("99+"));
        assert_eq!(label(u8::MAX).as_deref(), Some("99+"));
    }
}
