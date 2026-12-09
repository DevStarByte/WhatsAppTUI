# WhatsApp TUI

![Go 1.26](https://img.shields.io/badge/Go-1.26-00ADD8?style=flat-square&logo=go&logoColor=white)
![Rust](https://img.shields.io/badge/Rust-ratatui-DEA584?style=flat-square&logo=rust&logoColor=white)
![whatsmeow](https://img.shields.io/badge/WhatsApp-whatsmeow-25D366?style=flat-square&logo=whatsapp&logoColor=white)
![Status](https://img.shields.io/badge/status-alpha-orange?style=flat-square)
![License](https://img.shields.io/badge/license-MIT-blue?style=flat-square)

WhatsApp in your terminal: read and send messages and view images without a browser, Electron or the phone app.

The WhatsApp side is a Go backend built on [whatsmeow](https://github.com/tulir/whatsmeow); the interface is Rust with [ratatui](https://ratatui.rs). `whatsapp-backend` runs in the background and `whatsapp-tui` connects to it over a Unix socket (`backend.sock`, JSON lines, protocol in `internal/ipc`). It links as a device through WhatsApp's multi-device API, so your phone doesn't need to stay online. This is an alpha: core messaging and images work, but expect rough edges. Bug reports are welcome.

## Features

- **Three panels.** Chat list on the left, messages on the right, input at the bottom. `Tab` switches between them.
- **Chat order.** Chats are sorted like on your phone: pinned chats (📌) first, the most recently pinned on top, then all others by their latest activity. Pinning or unpinning on your phone updates the list live.
- **Search.** `/` or `Ctrl+F` filters chats by name or number.
- **Message yourself.** The list always has a chat with your own number, shown as "*Your name* (You)", for notes and links. Search for `you` to find it.
- **Deleted messages.** Messages the sender deletes stay in the history, shown in red with a `deleted` tag. If the original never arrived, a red "This message was deleted" placeholder is shown instead.
- **Edited messages.** Edits made on a phone show up live, with an `edited` tag. Press `h` in the message panel to show every earlier version above the current text. To edit one of your own messages, select it and press `e`: change the text and press Enter. WhatsApp allows this for 15 minutes after sending.
- **Replies and reactions.** In the message panel, `k`/`j` select a message: `r` replies to it, `+` reacts with an emoji (send an empty reaction to remove yours). Replies show the quoted message above them; reactions show under the message they belong to.
- **Send images and files.** Type `/file <path>` in the input. JPEG and PNG go as images, anything else as a document (up to 100 MB).
- **Read receipts.** Opening a chat marks its new messages as read on your phone and shows the sender blue ticks. Turn this off under Settings (`s` in the chat list).
- **Runs in the background.** Quitting the TUI leaves the WhatsApp backend running, so messages keep arriving, with desktop notifications. The next start opens instantly with everything up to date. `whatsapp-tui --stop` stops the backend.
- **Images, stickers and GIFs.** Received images, stickers and GIFs download by themselves and show inline: as real images in terminals with sixel, kitty or iTerm2 graphics, and as colored half blocks in any other true-color terminal. Stickers and GIFs show their first frame; GIFs need `ffmpeg` for that and show a small preview without it.

## Install

### Arch Linux

WhatsApp TUI is in the signed `[devstarbyte]` pacman repo. Add it to `/etc/pacman.conf`:

```ini
[devstarbyte]
SigLevel = Required
Server = https://raw.githubusercontent.com/DevStarByte/arch-repo/master/$arch
```

trust its signing key once:

```sh
curl -sL https://raw.githubusercontent.com/DevStarByte/arch-repo/master/devstarbyte.asc | sudo pacman-key --add -
sudo pacman-key --lsign-key 2F59DCCF36A08B6C4BB5556DF8E225736ED216F0
```

then install it:

```sh
sudo pacman -Sy whatsapp-tui
```

pacman keeps it up to date with `sudo pacman -Syu`. To keep WhatsApp connected from login on, even before you open the TUI, enable the backend service once:

```sh
systemctl --user enable --now whatsapp-backend
```

After an update, `systemctl --user restart whatsapp-backend` switches to the new version.

### First launch

A QR code appears in the app. On your phone, open WhatsApp, go to **Linked Devices → Link a Device** and scan it. The app connects and loads your chat history; from then on it connects by itself.

## Build and run

You need Go 1.26+, gcc (for SQLite) and Rust (cargo). `run.sh` installs them for your distro, builds and starts the app:

```sh
./run.sh --install arch   # or debian, fedora, opensuse
./run.sh
```

Or by hand:

```sh
go build -o whatsapp-backend ./cmd/whatsapp-backend
cargo build --release --manifest-path tui/Cargo.toml
cp tui/target/release/whatsapp-tui .
./whatsapp-tui
go test ./... && cargo test --manifest-path tui/Cargo.toml
```

The app keeps its files in the folder it's started from (the project folder with `run.sh`, `~/.local/share/whatsapp-tui/` with the pacman package):

| File | Contents |
| --- | --- |
| `whatsapp.db` | Login session |
| `messages.db` | Chat history and edit history |
| `media_cache/` | Downloaded images |
| `.log` | Log, moved to `.log.1` once it passes 5 MB. Message text is only logged with `--debug` |

These files are readable by your user only.

If the backend isn't running, `whatsapp-tui` starts it: it looks next to itself, on `PATH`, or at `$WHATSAPP_BACKEND`. The backend keeps running after you quit; stop it with `whatsapp-tui --stop` (or `./run.sh --stop`). `./run.sh --build` stops it for you, so the new build is used. Options: `--debug` writes debug details to the log, `--version` prints the version, `--help` lists the options.

If you remove this device on your phone, the backend stops and the app shows a new QR code to link it again.

To log out, run `./run.sh --logout` or delete `whatsapp.db`, then start the app again.

Releases: push a version tag (`git tag v0.1.0 && git push origin v0.1.0`). The release workflow runs the tests, publishes a GitHub release and updates `whatsapp-tui` in the `[devstarbyte]` repo. Tags with a `-` (`v0.2.0-beta.1`) become pre-releases and skip pacman. The PKGBUILD lives in `packaging/arch-repo/whatsapp-tui/`: edit it here, not in arch-repo.

## Controls

| Input | Action |
| --- | --- |
| Tab | Switch between panels |
| j / ↓, k / ↑ | Move down / up (in the message panel: select a message) |
| r / + | Reply to / react to the selected message (message panel) |
| /file &lt;path&gt; | Send an image or file (input) |
| Enter | Open a chat, or send the message in the input |
| / or Ctrl + F | Search chats (Enter opens, Tab keeps the filter, Esc clears it) |
| g / G | Jump to top / bottom |
| PgUp / PgDn | Scroll a page (also Ctrl + U / Ctrl + D in the message panel) |
| s | Settings: Space toggles read receipts (chat list) |
| e | Edit the selected message, if it's yours (message panel) |
| h | Show / hide the edit history of edited messages (message panel) |
| Mouse wheel | Scroll messages or move through the chat list |
| Ctrl + W | Delete the last word (input) |
| Ctrl + U / Ctrl + K | Delete to the start / end of the line (input) |
| Ctrl + A / Ctrl + E | Move the cursor to the start / end (input) |
| Esc | Go back, clear the selection, or cancel a reply, reaction or edit |
| q | Quit |

## License

Copyright (c) 2026 StarGames2025

WhatsApp TUI is open source under the [MIT License](LICENSE). It is not affiliated with WhatsApp or Meta.
