# WO 020 — Putting the GoFin TV app on the Fedora PC

The app is two files (`index.html`, `app.js`) plus a 90-line server. The server
does two jobs: it serves the app, and it passes the app's API calls through to
GoFin — because GoFin sends no cross-origin permissions, the app and the API
must arrive at the browser from ONE address. On the PC that address is
`localhost:8096` — a port the app itself treats as same-origin, so no special
link or setting is needed. (Proven shape: the same server runs the VM test rig;
verified in a real browser Nov 26 — live libraries, posters, the works.)

## Tonight, in order

### 1. Fedora up + on the network (by hand)
- Flash Fedora, install, get it on the home network. RAM stick in.
- In a terminal, turn on SSH so the files can be pushed:
  `sudo systemctl enable --now sshd`
- Note the PC's address for the push step below.

### 2. The files land (~5 min once SSH is up)
- `~/gofin-tv-app/` on the PC gets the app folder's contents (`index.html`,
  `app.js`, `logo-lockup.png`) plus `serve-tvapp.py` (pushed from
  `~/workspace/gofin-tv-app/app/` + `deploy/` here). The server serves any
  file in that folder and proxies everything else to GoFin.
- USB works too — same folder, same files.

### 3. The server becomes a service (one block, copy-paste)
```
mkdir -p ~/.config/systemd/user
cp ~/gofin-tv-app/gofin-tvapp.service ~/.config/systemd/user/
loginctl enable-linger $USER
systemctl --user enable --now gofin-tvapp
```
From then on the app is served at http://localhost:8096 from boot, before
anyone logs in, and restarts itself if it ever falls over.

### 4. Playback plumbing — do not skip (crew lane finding, Nov 25)
Fedora's Chromium cannot play H.264 at all without the RPM Fusion media
libraries, and most of the library is H.264/HLS:
```
sudo dnf install -y https://mirrors.rpmfusion.org/free/fedora/rpmfusion-free-release-$(rpm -E %fedora).noarch.rpm
sudo dnf install -y chromium chromium-libs-media-freeworld
```
Hardware decode (VA-API) works on the PC's Intel iGPU out of the box with
these in. 4K HEVC still transcodes on the GoFin server's Arc — the app just
plays what the server sends, same as the web face.

### 5. The app opens itself (kiosk)
```
mkdir -p ~/.config/autostart
cp ~/gofin-tv-app/gofin-tv.desktop ~/.config/autostart/
```
Reboot (or log out/in) → Chromium opens fullscreen on the app. No browser
chrome, no tabs. KDE Settings → Power Management: set screen energy saving
OFF for the TV seat so the picture never blanks mid-movie.

### 6. The remote (FLIRC)
The app takes five keys and nothing else:
| Remote button | Sends | Does |
|---|---|---|
| ↑ ↓ ← → | Arrow keys | Move (selected item pops — no highlight box) |
| OK | Enter | Open / play — and Enter again pauses in the player |
| Back | Escape | Back one level; in the player, leaves the player (and pauses) |

Program the FLIRC dongle once with the Flirc app (any computer — the mapping
lives on the dongle itself, not the PC). Plug it into the Fedora PC and the
remote just works, in the app and in KDE. Volume buttons: map them to the
system Volume Up/Down keys in the same pass.

## Tonight's shortcut (zero install)
If the evening runs long: open the PC's browser at the test rig on the GoFin
VM — same app, same live data:
http://127.0.0.1:8098/?server=http://127.0.0.1:8098
(The `?server=` part is needed on the FIRST visit only — the app remembers it
for that browser. The localhost install in steps 1–5 needs no such thing.)

## How it fits together
Fedora PC ── Chromium kiosk ──► http://localhost:8096 (the little server)
                                     ├─ app files from ~/gofin-tv-app/
                                     └─ API calls ──► 127.0.0.1:8096 (GoFin)
Nothing on the GoFin server changes. If the PC is off, nothing else notices.
