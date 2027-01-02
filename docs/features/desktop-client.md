# Factory Desktop

A small app for Linux and macOS that opens a Factory server you already have, with a tray icon and desktop notifications. It runs no agents and needs no Docker; the browser does the same work. The [desktop launcher](../guides/desktop-launcher.md) is another tool, which runs a local server.

It is pre-alpha: there is no release and no package repository.

## Install

Download a package from a run of the [desktop workflow](https://github.com/leehosanganson/factory/actions/workflows/desktop.yml), or [build it](../development/desktop.md). Artifacts expire after seven days and come as a zip file.

| System | Artifact | Install |
| --- | --- | --- |
| Debian, Ubuntu | `factory-desktop-linux` | `sudo apt install "./Factory Desktop_0.1.0_amd64.deb"` |
| Other Linux | `factory-desktop-linux` | Make the AppImage executable and run it. It needs FUSE 2, or `APPIMAGE_EXTRACT_AND_RUN=1`. It registers no menu entry and no `factory` links |
| macOS | `factory-desktop-macos`, from a manual run only | Drag the app to Applications |

On a Mac the app is not signed with a Developer ID or notarised, so Gatekeeper blocks a downloaded copy. Allow it only if it comes from this repository's workflow or your own build: on macOS 14 and earlier, Control-click it and choose **Open**; on macOS 15 and later, open it once, then choose **Open Anyway** under **System Settings → Privacy & Security**.

To upgrade, install a newer package over the old one; the app never updates itself. To remove it on Debian or Ubuntu, run `sudo apt remove factory-desktop`. Saved servers and sign-ins stay in `~/.config/com.leehosanganson.factory.desktop` until you delete that folder.

## Connect

Enter the server's host or HTTPS address, check it and select **Connect**. An [invitation link](../reference/desktop-links.md) works in the same field.

| Rule | Value |
| --- | --- |
| Sign-in | Password and second factor. **Single sign-on works only in the browser** |
| Certificate | The system must trust it; there is no way to accept an invalid one |
| HTTP | Only `http://localhost:PORT` and `http://127.0.0.1:PORT`, for development |
| Page that does not load | Fails after 20 seconds; the app retries after 2, 5, 15, 30 and 60 seconds, then stops |
| Close the window | Hides it. Show, switch server and quit are in the tray menu; on Linux this needs AppIndicator support |
| **Start at login** | Off by default. On Linux it stores the AppImage's path: turn it off and on after you move the file |

## Saved servers

Each server keeps its own cookies and site storage, also for two ports on one host. On macOS before 14, switching or quitting ends the sign-in. **Remove** deletes a server's entry and its local data, not your account. The list, `servers.json`, holds addresses, notification choices and times, and no passwords or tokens.

## Notifications

A notification comes when a request finishes or needs your answer, also while the window is hidden. The choice is per server, on by default for a new one. Only the active server notifies, and only while you are signed in.

| Rule | Value |
| --- | --- |
| Check | Newest 100 inbox entries every 15 seconds |
| After an error, also an expired sign-in | 15, 30, 60, 120, then 300 seconds |
| At start or reconnection | No alerts for older entries |
| Content | Fixed text. Request titles and questions never appear |
| Count on the tray and the Dock | Up to 99+ |

Quitting the app stops notifications.

## Security

- Pages from the server get no native commands. Only the confirmed address opens in the app, also after a redirect; other web links open in the system browser.
- The dashboard in the app cannot download files or ask for device permissions. Use the browser for downloads.

## Not available

No Windows, RPM or Flatpak package is available.
