# Develop Factory Desktop

[Factory Desktop](../features/desktop-client.md) is a Tauri 2 app in `desktop/`. It shows the server's own pages in a separate webview without Tauri scripts, commands or capabilities.

## Requirements

- Stable Rust with Clippy and rustfmt, and the [Tauri platform prerequisites](https://v2.tauri.app/start/prerequisites/).
- Linux: WebKitGTK 4.1, GTK 3, Ayatana AppIndicator, librsvg, OpenSSL, libxdo, pkg-config and patchelf.
- macOS: the Xcode command line tools.

## Build and check

```sh
cargo install tauri-cli --version '=2.12.6' --locked &&
make desktop-check &&
cargo run --locked --manifest-path desktop/Cargo.toml &&
make desktop-build
```

Packages appear under `desktop/target/release/bundle/`. For one type, run `cargo tauri build --bundles deb` in `desktop/`, or `appimage`, `app` or `dmg`. The AppImage build downloads linuxdeploy, which needs glibc and FUSE 2, or `APPIMAGE_EXTRACT_AND_RUN=1`.

Smoke test on Linux, after a debug build, with Node.js, xdotool and Xvfb:

```sh
cd desktop && dbus-run-session -- xvfb-run -a node smoke.mjs target/debug/factory-desktop
```

With Openbox, wmctrl and Dunst, `TEST_NOTIFICATIONS=1` adds the notification checks.

## Workflow

`.github/workflows/desktop.yml` runs when `desktop/` changes. Pull requests and `main` check Linux and macOS and keep the Linux packages; a manual run also keeps the macOS disk image. It publishes no release.

## Code

| File | Subject |
| --- | --- |
| `src/policy.rs` | Which addresses may open in the app |
| `src/links.rs` | Invitation and `factory://` links |
| `src/remote.rs` | The webview of the server |
| `src/servers.rs` | Saved servers |
| `src/alerts.rs`, `src/inbox.js` | Notifications: a native timer asks the page to read the signed-in inbox, so the cookie stays in WebKit |
| `ui/` | The connection window |

## Rules

- Give the server's page no native command, and keep titles and questions out of notifications.
- The updater stays off until distribution is approved. A later one must verify updates against a pinned public key. `tests/packaging.rs` fails if an updater appears earlier.
