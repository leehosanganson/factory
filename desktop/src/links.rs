use crate::policy;
use percent_encoding::percent_decode_str;
use serde::Serialize;
use std::sync::Mutex;

// Never serialize or format the invitation itself, even for diagnostics.
pub struct Link {
    origin: String,
    token: Option<String>,
}

fn origin(raw: &str) -> Option<String> {
    let (scheme, host) = raw.split_once("://")?;
    if !matches!(scheme, "https" | "http")
        || host.contains(['/', '%', '&'])
        || raw.chars().any(|c| c.is_whitespace() || c.is_control())
    {
        return None;
    }
    Some(policy::server(raw)?.origin().ascii_serialization())
}

fn invitation(server: &str, token: &str) -> Option<Link> {
    if token.len() != 43
        || !token
            .bytes()
            .all(|b| b.is_ascii_alphanumeric() || matches!(b, b'_' | b'-'))
    {
        return None;
    }
    Some(Link {
        origin: origin(server)?,
        token: Some(token.to_owned()),
    })
}

pub fn deep(raw: &str) -> Option<Link> {
    let (action, rest) = raw.strip_prefix("factory://")?.split_once("?server=")?;
    let (encoded, token) = rest
        .split_once('#')
        .map_or((rest, None), |(s, t)| (s, Some(t)));
    let server = percent_decode_str(encoded).decode_utf8().ok()?;
    match (action, token) {
        ("open", None) => Some(Link {
            origin: origin(&server)?,
            token: None,
        }),
        ("invite", Some(token)) => invitation(&server, token),
        _ => None,
    }
}

fn typed(address: &str) -> Option<Link> {
    if let Some((server, token)) = address.trim().split_once("/ui/invite#") {
        return invitation(server, token);
    }
    Some(Link {
        origin: policy::server(address)?.origin().ascii_serialization(),
        token: None,
    })
}

#[derive(Debug, Serialize)]
pub struct Confirmation {
    origin: String,
    invite: bool,
    id: u64,
}

// Bind confirmation to one request, even when another link arrives for the same host.
#[derive(Default)]
pub struct Pending {
    id: u64,
    link: Option<Link>,
}

impl Pending {
    pub fn replace(&mut self, link: Link) {
        self.submit(Some(link));
    }

    // A typed address supersedes any earlier link, even when it is invalid.
    fn submit(&mut self, link: Option<Link>) -> Option<Confirmation> {
        self.id += 1;
        self.link = link;
        self.preview()
    }

    // Only the confirmation the form shows may be dismissed; a newer link stays.
    fn cancel(&mut self, id: u64) {
        if self.id == id {
            self.link = None;
        }
    }

    pub fn preview(&self) -> Option<Confirmation> {
        let link = self.link.as_ref()?;
        Some(Confirmation {
            origin: link.origin.clone(),
            invite: link.token.is_some(),
            id: self.id,
        })
    }

    pub fn take(&mut self, id: u64, origin: &str) -> Result<Option<String>, &'static str> {
        if self.id != id || !self.link.as_ref().is_some_and(|l| l.origin == origin) {
            return Err("Confirm the new server address.");
        }
        Ok(self.link.take().unwrap().token)
    }
}

pub static PENDING: Mutex<Pending> = Mutex::new(Pending { id: 0, link: None });

#[tauri::command]
pub fn normalize(address: Option<String>) -> Option<Confirmation> {
    let mut pending = PENDING.lock().unwrap();
    match address {
        Some(address) => pending.submit(typed(&address)),
        None => pending.preview(),
    }
}

#[tauri::command]
pub fn cancel(id: u64) {
    PENDING.lock().unwrap().cancel(id);
}

#[cfg(test)]
mod tests {
    use super::*;
    const TOKEN: &str = "ABCDEFGHIJKLMNOPQRSTUVWXYZ_0123456789-abcde";

    #[test]
    fn accepts_origins_and_factory_invitations() {
        let open = deep("factory://open?server=https://EXAMPLE.org:443").unwrap();
        assert_eq!(open.origin, "https://example.org");
        assert!(open.token.is_none());
        for link in [
            deep(&format!(
                "factory://invite?server=https%3A%2F%2FEXAMPLE.org%3A8443#{TOKEN}"
            )),
            typed(&format!("https://example.org:8443/ui/invite#{TOKEN}")),
        ] {
            let mut pending = Pending::default();
            pending.replace(link.unwrap());
            let confirmation = pending.preview().unwrap();
            assert_eq!(confirmation.origin, "https://example.org:8443");
            assert!(confirmation.invite);
            assert!(!format!("{confirmation:?}").contains(TOKEN));
            assert!(!serde_json::to_string(&confirmation)
                .unwrap()
                .contains(TOKEN));
            assert!(pending.take(confirmation.id, "https://other.org").is_err());
            assert_eq!(
                pending
                    .take(confirmation.id, &confirmation.origin)
                    .unwrap()
                    .as_deref(),
                Some(TOKEN)
            );
            assert!(pending.take(confirmation.id, &confirmation.origin).is_err());
        }
    }

    #[test]
    fn replacement_invalidates_confirmation() {
        let mut pending = Pending::default();
        let raw = format!("factory://invite?server=http://localhost:8080#{TOKEN}");
        pending.replace(deep(&raw).unwrap());
        let old = pending.preview().unwrap();
        pending.replace(deep(&raw).unwrap());
        assert!(pending.take(old.id, &old.origin).is_err());
    }

    #[test]
    fn back_or_any_typed_address_drops_the_link() {
        let raw = format!("factory://invite?server=http://localhost:8080#{TOKEN}");
        let mut pending = Pending::default();
        pending.replace(deep(&raw).unwrap());
        let shown = pending.preview().unwrap();
        assert!(pending
            .submit(typed("https://host/ui/invite#short"))
            .is_none());
        assert!(pending.preview().is_none());
        assert!(pending.take(shown.id, &shown.origin).is_err());

        pending.replace(deep(&raw).unwrap());
        let shown = pending.preview().unwrap();
        pending.cancel(shown.id);
        assert!(pending.preview().is_none());
        assert!(pending.take(shown.id, &shown.origin).is_err());

        pending.replace(deep(&raw).unwrap());
        let shown = pending.preview().unwrap();
        let typed = pending.submit(typed("example.org")).unwrap();
        assert_eq!(typed.origin, "https://example.org");
        assert!(!typed.invite);
        assert!(pending.take(shown.id, &shown.origin).is_err());
    }

    #[test]
    fn stale_open_leaves_the_newer_link_to_confirm() {
        let mut pending = Pending::default();
        pending.replace(deep("factory://open?server=https://first.example").unwrap());
        let first = pending.preview().unwrap();
        pending.replace(
            deep(&format!(
                "factory://invite?server=https://second.example#{TOKEN}"
            ))
            .unwrap(),
        );
        assert!(pending.take(first.id, &first.origin).is_err());
        pending.cancel(first.id);
        let second = pending.preview().unwrap();
        assert_eq!(second.origin, "https://second.example");
        assert!(second.invite);
        assert_eq!(
            pending.take(second.id, &second.origin).unwrap().as_deref(),
            Some(TOKEN)
        );
    }

    #[test]
    fn rejects_other_forms_and_ambiguous_servers() {
        for server in [
            "example.org",
            "https://",
            "ftp://host",
            "https://a:99999",
            "http://example.org",
            "https://user:p@host",
            "https://@host",
            "https://host/ui",
            "https://host/../",
            "https://host?foo",
            "https://host&server=https://other",
            "https://host%2fui",
            "https://host%0A",
        ] {
            assert!(deep(&format!("factory://open?server={server}")).is_none());
            assert!(deep(&format!("factory://invite?server={server}#{TOKEN}")).is_none());
            assert!(typed(&format!("{server}/ui/invite#{TOKEN}")).is_none());
        }
        for raw in [
            "other://open?server=https://host",
            "factory://evil?server=https://host",
            "factory://open/path?server=https://host",
            "factory://open?server=https://host#",
            "factory://invite?server=https://host",
            "factory://invite?server=https://host#short",
            "factory://invite?server=https://host#",
        ] {
            assert!(deep(raw).is_none());
        }
        assert!(deep(&format!(
            "factory://invite?server=https://host#{TOKEN}#extra"
        ))
        .is_none());
    }
}
