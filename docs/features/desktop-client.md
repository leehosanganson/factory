# Factory Desktop

Factory Desktop is a small Tauri 2 client for an existing Factory server. The server supplies the dashboard, runs the agents and keeps repositories and model credentials. You do not need Docker, a local server or an agent on your computer. The browser remains a full alternative. The [desktop launcher](../guides/desktop-launcher.md) is a different tool for operators who run a local server.

## Connect

Enter the host or HTTPS address your team gave you, such as `factory.example.com` or `https://factory.example.com:8443/ui/`. Check the full address, then select **Connect**. Sign in on the server's own page with your password and, if required, your second factor. For single sign-on, use your browser instead.

The app reopens the last server you selected. If a dashboard page fails to load or takes longer than 20 seconds, choose **Retry** or **Switch server**. While the connection window is open, the app retries after 2, 5, 15, 30 and 60 seconds, then stops. Check your network and the server address. The system must trust the server certificate. There is no option to accept an invalid certificate.

Closing a window hides it. Use the tray or menu bar icon to **Show Factory**, **Switch server** or **Quit Factory**. Linux needs a desktop environment with AppIndicator support to show this menu.

## Desktop notifications

When you confirm a new server, **Notify me when a request needs me or is finished** is checked by default. Clear it before connecting if you do not want alerts. Saved servers keep their own settings. Change the active server's setting with **Notifications** in the tray menu. While you are signed in, the active server can alert you when a request finishes or needs your answer. This works with the window open or closed to the tray. **Quit Factory** stops alerts.

Check **Start at login** to reconnect to your last server in the tray without opening a window when you sign in to your computer. This setting applies to the whole app and starts off. Launch Factory normally or choose **Show Factory** to see the window. On Linux, the login entry records the AppImage path. If you move or rename the file, turn **Start at login** off and back on from the new location.

Factory checks the newest 100 inbox entries every 15 seconds. After network or server errors, including expired sign-ins, it waits 15, 30, 60, 120 and then 300 seconds between attempts. A successful read restores the 15-second interval. The first check sets the starting point, so the app does not replay old alerts on launch or reconnection. Several updates in one check share a banner. Click it to show the dashboard and open the newest request. Banner visibility and click support depend on your desktop's notification settings and service. If notifications are blocked, Factory does not override that choice.

The tray label (where supported) and the macOS Dock show the number of unseen updates, up to **99+**. Focus the request board or open an alert to clear it. Switching servers or turning notifications off clears the count and disables earlier alerts' links.

## Invitations and desktop links

Paste the whole invitation link (`https://factory.example.com/ui/invite#<token>`) into **Server address or invitation link** and select **Continue**. Check the hostname and port against the address your team gave you, then select **Open invitation**. The server's invitation page opens in that server's profile. If the page fails to load, open the original invitation again. Retrying a connection opens the dashboard without the invitation.

When Factory Desktop is registered as the `factory` link handler, it also accepts these links, including while it is running:

- `factory://open?server=https%3A%2F%2Ffactory.example.com` asks you to confirm the server before opening its dashboard.
- `factory://invite?server=https%3A%2F%2Ffactory.example.com#<token>` asks you to confirm the invitation, even for a saved server.

A newer link replaces a confirmation you have not opened yet, even if it arrives while you select **Open invitation** or **Connect**. **Back** or entering another address discards the link, including when the address is invalid.

Use an HTTPS origin without credentials, path or query. The origin may be percent-encoded. The invitation token is the 43-character fragment from the original link. The app saves only the server details, not the link. The fragment is not part of the HTTP request for the page. The page sends the token to the confirmed server to check and accept the invitation. Treat links as secrets: on Linux the desktop passes the link as a process argument. Paste the original web link instead if you do not want it in the command line.

## Saved servers

Choose **Switch server** in the tray to open a saved server, or **Manage servers** to see the list. Select a server to connect, **Add server** to confirm another address, or **Remove** to delete an entry and its local browser data. Removing a server does not delete your account.

The app stores confirmed origins (scheme, host and port), hostnames, notification preferences and last-used times in `servers.json` in its `com.leehosanganson.factory.desktop` config directory. It imports the previous `server` file on first use. The app does not copy passwords or tokens into this list.

WebKit keeps cookies and site storage separate for each origin, even for two ports on the same host. Linux uses a directory per origin under `profiles` in the app config directory. macOS 14 and later use separate WebKit data stores. Sign-in can survive switching and restarting until you sign out or your session expires. Earlier macOS versions use a private view and lose the session when you switch servers or quit.

## Security boundaries

- The bundled form has a restrictive content security policy and permission to normalize an address, list and remove saved servers and connect. The separate remote view uses Wry (Tauri's webview library) without a native command bridge, Tauri scripts or capabilities. It loads `/ui/` or `/ui/invite` directly, not a bundled copy or a proxy.
- Browser push and native notifications are separate. Wry cannot grant web notification permission on both platforms. Instead, a native timer asks the top-level WebKit page to read the same signed-in inbox that feeds browser push. This keeps the session cookie in WebKit and avoids depending on hidden page timers. The page gets no native commands. The app accepts only bounded lists of known statuses and same-origin request links. The app supplies the banner text, not the website, so request titles and questions stay out of notifications.
- Only the confirmed origin can open inside the dashboard. The same rule applies to redirects and new windows. Same-origin popups reuse the window. Other HTTP and HTTPS links go to the system browser. Unsupported schemes and links with embedded credentials are refused. The dashboard denies permission requests and downloads.
- HTTP inside the app is for development only. Enter `http://localhost:PORT` or `http://127.0.0.1:PORT` explicitly. The form warns that the connection is not encrypted. Use HTTPS for real sign-in.

## Install

Factory Desktop is pre-alpha. There are no published releases or package repositories yet. Build the packages yourself (see [Build and check](#build-and-check)) or download them from a run of the [desktop workflow](../../.github/workflows/desktop.yml): pull request and `main` runs keep the Linux packages as the `factory-desktop-linux` artifact, and a manual run also keeps the macOS disk image as `factory-desktop-macos`. Workflow artifacts expire after seven days.

On Debian or Ubuntu, install the deb with `sudo apt install "./Factory Desktop_0.1.0_amd64.deb"`. The package depends on Ayatana AppIndicator, WebKitGTK 4.1 and GTK 3, and adds `factory-desktop` to `/usr/bin`, a **Factory Desktop** menu entry and the `factory` link handler. Remove it with `sudo apt remove factory-desktop`. Removing the package keeps your saved servers and sign-ins in `~/.config/com.leehosanganson.factory.desktop`; delete that directory to clear them.

On other Linux distributions, make the AppImage executable with `chmod +x "Factory Desktop_0.1.0_amd64.AppImage"` and run it. It needs FUSE 2; without it, set `APPIMAGE_EXTRACT_AND_RUN=1`. The AppImage does not register a menu entry or the `factory` link handler, so paste invitation links into the app instead.

Workflow artifacts download as a zip file, so unzip it first. On macOS, open the disk image and drag **Factory Desktop** to **Applications**. The app is ad-hoc signed, not signed with an Apple Developer ID or notarized, so Gatekeeper blocks the first launch of a downloaded copy. On macOS 14 and earlier, Control-click (or right-click) the app in **Applications**, choose **Open**, then confirm **Open**. On macOS 15 and later, try to open it once, then go to **System Settings** > **Privacy & Security** and choose **Open Anyway**. Only do this for a disk image you built yourself or downloaded from this repository's workflow. Copies you build locally are not quarantined and open normally.

## Updates

Automatic updates are off. The app has no updater, does not check for new versions and produces no update artifacts, so there is no update channel that could install a tampered or unsigned build. Install a newer package over the old one to upgrade; saved servers are kept. Updates stay off until distribution is approved. Any future updater must verify updates against a pinned public key and reject invalid or unsigned updates, and the packaging tests in `desktop/tests/packaging.rs` fail if an updater is added before then.

## Build and check

Install stable Rust with Clippy and rustfmt, the [Tauri platform prerequisites](https://v2.tauri.app/start/prerequisites/) and the Tauri 2 CLI. Linux needs WebKitGTK 4.1, GTK 3, Ayatana AppIndicator, librsvg, OpenSSL, libxdo, pkg-config and patchelf. On macOS install the Xcode command line tools. From the repository root:

```sh
cargo install tauri-cli --version '=2.12.6' --locked
make desktop-check
cargo run --locked --manifest-path desktop/Cargo.toml
make desktop-build
```

Find bundles under `desktop/target/release/bundle/`: AppImage and deb on Linux, unsigned app and dmg on macOS. To build one package type, run `cargo tauri build --bundles deb` (or `appimage`, `app`, `dmg`) in `desktop/`. Building the AppImage downloads linuxdeploy, which needs a glibc system with FUSE 2 or `APPIMAGE_EXTRACT_AND_RUN=1`. The [desktop workflow](../../.github/workflows/desktop.yml) checks the Rust code on Linux and compiles and tests it on macOS, builds the Linux packages, installs the deb and checks that it registers the `factory` link handler and its binary, runs a headless smoke test against the installed binary and checks that the AppImage opens its window. A manual run (workflow dispatch) also builds the macOS app and disk image, verifies the image, the ad-hoc signature and the `factory` link handler, and checks that the app starts. The workflow keeps the packages as artifacts for seven days. It does not tag, sign with a developer identity, notarize or publish releases. To repeat the smoke test on Linux with Node.js, xdotool and Xvfb installed, run `cd desktop && dbus-run-session -- xvfb-run -a node smoke.mjs target/debug/factory-desktop` after a debug build. The test uses two disposable loopback servers. It checks migration, redirects, the absence of a native bridge, cookie isolation across ports, persistence after restart, recovery after a later HTTP 503 response, invitation confirmation on first and subsequent launches, and a link that arrives while you open another confirmation. With Openbox, wmctrl and Dunst installed, set `TEST_NOTIFICATIONS=1` for the smoke test to close the window, check native delivery and activate the notification to reopen the request.

## Not included

This version does not implement desktop single sign-on, Windows builds, rpm or Flatpak packages, Developer ID signing or notarization, published releases or automatic updates.
