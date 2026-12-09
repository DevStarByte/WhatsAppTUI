# WhatsApp TUI

![Go 1.26](https://img.shields.io/badge/Go-1.26-00ADD8?style=flat-square&logo=go&logoColor=white)
![Bubble Tea](https://img.shields.io/badge/TUI-Bubble%20Tea-FF5F87?style=flat-square)
![whatsmeow](https://img.shields.io/badge/WhatsApp-whatsmeow-25D366?style=flat-square&logo=whatsapp&logoColor=white)
![Status](https://img.shields.io/badge/status-alpha-orange?style=flat-square)
![License](https://img.shields.io/badge/license-MIT-blue?style=flat-square)

WhatsApp in your terminal: read and send messages and view images without a browser, Electron or the phone app.

Built with Go, [Bubble Tea](https://github.com/charmbracelet/bubbletea) and [whatsmeow](https://github.com/tulir/whatsmeow). It links as a device through WhatsApp's multi-device API, so your phone doesn't need to stay online. This is an alpha: core messaging and images work, but expect rough edges. Bug reports are welcome.

## Features

- **Three panels.** Chat list on the left, messages on the right, input at the bottom. `Tab` switches between them.
- **Chat order.** Chats are sorted like on your phone: pinned chats (📌) first, the most recently pinned on top, then all others by their latest activity. Pinning or unpinning on your phone updates the list live.
- **Search.** `/` or `Ctrl+F` filters chats by name or number.
- **Message yourself.** The list always has a chat with your own number, shown as "*Your name* (You)", for notes and links. Search for `you` to find it.
- **Deleted messages.** Messages the sender deletes stay in the history, shown in red with a `deleted` tag. If the original never arrived, a red "This message was deleted" placeholder is shown instead.
- **Edited messages.** They show their current text with an `edited` tag. Press `e` in the message panel to show every earlier version above it.
- **Replies and reactions.** In the message panel, `k`/`j` select a message: `r` replies to it, `+` reacts with an emoji (send an empty reaction to remove yours). Replies show the quoted message above them; reactions show under the message they belong to.
- **Send images and files.** Type `/file <path>` in the input. JPEG and PNG go as images, anything else as a document (up to 100 MB).
- **Read receipts.** Opening a chat marks its new messages as read on your phone and shows the sender blue ticks. Turn this off under Settings (`s` in the chat list).
- **Images, stickers and GIFs.** Received images, stickers and GIFs download by themselves and show inline, drawn with `chafa` if it's installed and with colored half blocks if not. Works in any true-color terminal. Stickers and GIFs show their first frame; GIFs need `ffmpeg` for that and show a small preview without it.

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

pacman keeps it up to date with `sudo pacman -Syu`. Optionally install `chafa` for sharper images.

### First launch

A QR code appears in the terminal. On your phone, open WhatsApp, go to **Linked Devices → Link a Device** and scan it. The app connects and loads your chat history; from then on it connects by itself.

## Build and run

You need Go 1.26+ and gcc (for SQLite); `chafa` is optional. `run.sh` installs them for your distro, builds and starts the app:

```sh
./run.sh --install arch   # or debian, fedora, opensuse
./run.sh
```

Or by hand:

```sh
go build -o whatsapp-tui ./cmd/whatsapp-tui
./whatsapp-tui
go test ./...
```

The app keeps its files in the folder it's started from (the project folder with `run.sh`, `~/.local/share/whatsapp-tui/` with the pacman package):

| File | Contents |
| --- | --- |
| `whatsapp.db` | Login session |
| `messages.db` | Chat history and edit history |
| `media_cache/` | Downloaded images |
| `.log` | Log, moved to `.log.1` once it passes 5 MB. Message text is only logged with `--debug` |

These files are readable by your user only.

Options: `--debug` writes debug details to the log, `--version` prints the version, `--help` lists the options.

If you remove this device on your phone, the header shows "logged out": start the app again to link it with a new QR code.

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
| e | Show / hide the edit history of edited messages (message panel) |
| Mouse wheel | Scroll messages or move through the chat list |
| Ctrl + W | Delete the last word (input) |
| Ctrl + U / Ctrl + K | Delete to the start / end of the line (input) |
| Ctrl + A / Ctrl + E | Move the cursor to the start / end (input) |
| Esc | Go back, clear the selection, or cancel a reply or reaction |
| q | Quit |

## License

Copyright (c) 2026 StarGames2025

WhatsApp TUI is open source under the [MIT License](LICENSE). It is not affiliated with WhatsApp or Meta.
