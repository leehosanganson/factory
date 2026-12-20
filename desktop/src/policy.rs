use tauri::Url;

fn web_url(raw: &str) -> Option<Url> {
    let authority = raw.split_once("://")?.1.split(['/', '?', '#']).next()?;
    if authority.is_empty() || authority.contains('@') || raw.contains(['\\', '\n', '\r', '\t']) {
        return None;
    }
    let url = Url::parse(raw).ok()?;
    (matches!(url.scheme(), "https" | "http")
        && url.username().is_empty()
        && url.password().is_none())
    .then_some(url)
}

pub fn server(input: &str) -> Option<Url> {
    let input = input.trim();
    let address = if input.contains("://") {
        input.to_owned()
    } else {
        format!("https://{input}")
    };
    let (_, rest) = address.split_once("://")?;
    let (host, path) = rest.split_once('/').unwrap_or((rest, ""));
    if host.is_empty()
        || host.ends_with(':')
        || !matches!(path, "" | "ui" | "ui/")
        || address.contains(['?', '#'])
    {
        return None;
    }
    let mut url = web_url(&address)?;
    if url.scheme() == "http"
        && !matches!(
            host.split(':').next()?.to_ascii_lowercase().as_str(),
            "localhost" | "127.0.0.1"
        )
    {
        return None;
    }
    url.set_path("/ui/");
    Some(url)
}

#[derive(Debug, PartialEq)]
pub enum Route {
    Dashboard,
    Browser(Url),
    Refuse,
}

pub fn route(server: &Url, raw: &str) -> Route {
    match web_url(raw) {
        Some(url) if url.origin() == server.origin() => Route::Dashboard,
        Some(url) => Route::Browser(url),
        None => Route::Refuse,
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn canonicalizes_the_origin_and_loads_ui() {
        for address in [
            " EXAMPLE.org ",
            "https://example.org/ui",
            "HTTPS://example.org:443/ui/",
        ] {
            assert_eq!(server(address).unwrap().as_str(), "https://example.org/ui/");
        }
        assert_eq!(
            server("bücher.example:8443").unwrap().as_str(),
            "https://xn--bcher-kva.example:8443/ui/"
        );
        assert_eq!(server("localhost").unwrap().scheme(), "https");
    }

    #[test]
    fn only_explicit_loopback_http_is_for_development() {
        for host in ["localhost:8000", "127.0.0.1", "LOCALHOST"] {
            assert_eq!(server(&format!("http://{host}")).unwrap().scheme(), "http");
        }
        for host in [
            "example.org",
            "localhost.example.org",
            "[::1]",
            "127.1",
            "2130706433",
            "localhost@evil.org",
        ] {
            assert!(server(&format!("http://{host}")).is_none());
        }
    }

    #[test]
    fn rejects_secrets_and_ambiguous_addresses() {
        for input in [
            "",
            "https:///host",
            "https://",
            "ftp://host",
            "host:99999",
            "user:pass@host",
            "host?key",
            "host/ui/invite#token",
            "host/other",
            "host\\evil",
            "https://host\n.evil",
        ] {
            assert!(server(input).is_none(), "{input}");
        }
    }

    #[test]
    fn links_redirects_and_popups_must_match_scheme_host_and_port() {
        let base = server("example.org").unwrap();
        assert_eq!(
            route(&base, "https://EXAMPLE.org:443/ui/sign-in?x=1#top"),
            Route::Dashboard
        );
        for raw in [
            "https://example.org.evil/",
            "http://example.org/",
            "https://example.org:444/",
            "https://other.example.org/",
        ] {
            assert_eq!(route(&base, raw), Route::Browser(Url::parse(raw).unwrap()));
        }
        for raw in [
            "javascript:alert(1)",
            "data:text/html,test",
            "file:///etc",
            "tauri://localhost",
            "blob:https://example.org/id",
            "https://example.org@evil.org",
            "about:blank",
            "invalid",
        ] {
            assert_eq!(route(&base, raw), Route::Refuse);
        }
    }
}
