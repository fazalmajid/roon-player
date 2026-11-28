# roon-player

A webapp to control [Roon](https://roon.app) on Linux.

![Roon Player web UI: zones, now playing, volume, search and play queue](screenshot.png)

`roon-player` is a single Go binary that runs on a Linux desktop with a USB DAC.
It does two jobs:

1. **Remote control.** It registers with a Roon Core as an extension and serves
   a local web UI for transport, volume, queue and search.
2. **DAC handover.** While it runs, it takes the DAC away from PipeWire and
   starts RoonBridge. On exit it stops RoonBridge and gives the DAC back.

It is written in Go, with the web UI embedded in the executable. Node.js is not
needed: the Roon protocols were reimplemented in Go, using Roon Labs' official
Node.js SDK, [node-roon-api](https://github.com/RoonLabs/node-roon-api), as the
reference.

The code was written with an AI coding agent; the prompts are in
[PROMPT.md](PROMPT.md).

## Features

- Automatic Core discovery, plus a manual host/port form shown while no Core
  has been found
- Zone list, with the selected zone remembered across restarts
- Now playing, with artwork
- Play/pause, stop, previous, next, seek, shuffle, loop and Roon Radio
- Volume and mute for each output in the zone
- Play queue (up to 100 items); click a track to play from there
- One search box for everything, library and Qobuz alike, with drill-down and
  one-click play (up to 100 results per level); Qobuz albums are marked `(Qobuz)`
- Compact stream quality, e.g. `PCM 44/16` or `DSD64`
- Live updates over Server-Sent Events; Space toggles play/pause

## Requirements

- Linux with PipeWire and WirePlumber (`wpctl`)
- A Roon Core reachable over the network
- RoonBridge installed as a systemd service named `roonbridge`, or as a
  daemontools service in `/service/roonbridge`
- A DAC that `wpctl status` lists as `xCORE USB Audio 2.0` with an `[alsa]` tag
- Permission to start and stop that service through `sudo`
- Go, at the version given in `go.mod` or later, to build

The DAC name, profile numbers and service name are hard-coded; see
[Adapting it](#adapting-it). If the bridge setup fails, the error is shown in
the UI and the remote control still works.

Commands are run through `sudo` in the background, so passwordless access is
the practical choice. If `/service/roonbridge` exists, `svc` and `svstat` are used,
otherwise `systemctl`. For example, with the paths your system uses, include
whichever line applies:

```
youruser ALL=(root) NOPASSWD: /usr/bin/systemctl start roonbridge, /usr/bin/systemctl stop roonbridge
youruser ALL=(root) NOPASSWD: /usr/bin/svc -u /service/roonbridge, /usr/bin/svc -d /service/roonbridge, /usr/bin/svstat /service/roonbridge
```

## Build and run

```sh
go build
./roon-player
```

The web assets are embedded in the binary. By default it listens on a random
port on `127.0.0.1`, logs the URL and opens a browser.

| Flag          | Default | Meaning                                |
|---------------|---------|----------------------------------------|
| `-port N`     | `0`     | TCP port to listen on; 0 means random  |
| `-no-browser` | off     | Do not open a browser window           |

### First run

1. Start `roon-player` and wait for it to find the Core.
2. In Roon, go to **Settings → Extensions** and click **Enable** next to
   **Roon Web Player**.
3. If the DAC's zone does not appear, enable it under **Settings → Audio**.

### Stopping

Use **Quit & Disable Bridge**, or send SIGINT, SIGTERM or SIGHUP. Closing the
browser tab does not stop the server. Shutdown stops RoonBridge and restores the
PipeWire profile, unless startup failed before changing anything (for example,
because the DAC was not found). After a SIGKILL or crash, run `./roon.sh off`.

## Switching the DAC by hand

`roon.sh` performs the same handover without the web UI:

```sh
./roon.sh on    # set the PipeWire profile to 0 (off), start RoonBridge
./roon.sh off   # stop RoonBridge, set the profile to 1 (analog stereo)
```

## Configuration

State is stored as JSON, readable only by its owner: Core authorization tokens, the paired Core ID and the
selected zone. The path is chosen as follows:

1. `config.json` in the current directory, if it exists
2. Otherwise `roon-web-player/config.json` in the user config directory
   (`$XDG_CONFIG_HOME`, or `~/.config`). If it does not exist, it is seeded
   from `roon-player/config.json`, the location used by early versions, when
   that is present.

State is kept on the server side, so the UI works with browser cookies disabled.
Deleting the file discards the stored tokens, so the extension may have to be
enabled in Roon again.

## How it works

```
browser <-- HTTP + SSE --> roon-player <-- MOO over WebSocket --> Roon Core
                                |
                                +-- wpctl, sudo (systemctl or svc) --> DAC, RoonBridge
```

- **Discovery (SOOD).** A UDP query goes out every 5 seconds, by multicast to
  `239.255.90.90:9003`, by broadcast, and to localhost. Cores on another subnet
  may need the manual form, whose port defaults to 9330.
- **Protocol (MOO/1).** Messages with HTTP-like headers are carried over a
  WebSocket at `ws://<core>:<port>/api`.
- **Registration.** The extension ID is `com.local.roon.webplayer.v2`, and it
  requires the transport:2, image and browse services. The first version of the
  program used only transport:1 and image; queue and search need the wider
  permissions. If a token from that v1 registration is saved, it is used for
  playback until v2 is authorized. A Core that has been found but not yet
  authorized is shown in the UI with a prompt to enable the extension.
- **Search.** Uses Roon's `search` browse hierarchy, which covers the library and
  Qobuz together. Roon's per-source search prompts are filtered out.
- **Initial zone.** The saved zone is used if available. Otherwise the choice is
  a zone whose name suggests the USB DAC (`xcore`, `usb`, `questyle`), then a
  playing zone, then the first one.
- **Stream format.** Read from `/proc/asound` and from
  `/var/roon/RAATServer/Logs/RAATServer_log.txt`.
- **UI.** Go templates and [htmx](https://htmx.org), plus a small `app.js`.

### Source layout

| Path                | Contents                                             |
|---------------------|------------------------------------------------------|
| `main.go`           | HTTP server, handlers, SSE, startup and shutdown     |
| `bridge.go`         | DAC handover (`wpctl`; `systemctl` or `svc`)         |
| `stream_quality.go` | Stream format detection                              |
| `roon/sood.go`      | Core discovery                                       |
| `roon/moo.go`       | MOO message protocol                                 |
| `roon/client.go`    | Registration, zones, queue, browse, transport, state |
| `web/`              | Embedded templates, CSS and JavaScript               |
| `roon.sh`           | Manual DAC handover                                  |
| `main_test.go`      | End-to-end test against a mock Core                  |
| `fixes_test.go`     | Tests of request checks, bridge and v1 fallback      |
| `AGENTS.md`         | Notes for maintainers                                |
| `PROMPT.md`         | Prompts used to write the program                    |

Direct dependencies are `github.com/gorilla/websocket` and `golang.org/x/sys`.

### HTTP endpoints

Parameters are form fields or query parameters. Most actions return an HTML
fragment for htmx. `/`, `/ui/player`, `/api/state`, `/api/events` and `/api/image`
are GET; everything else must be POST.

| Endpoint             | Parameters                                   | Action                            |
|----------------------|----------------------------------------------|-----------------------------------|
| `/`                  |                                              | Full page                         |
| `/ui/player`         |                                              | Player fragment                   |
| `/api/state`         |                                              | Current state as JSON             |
| `/api/events`        |                                              | SSE: `player-update`, `seek-update` |
| `/api/image`         | `key`, `scale`, `width`, `height`, `format`  | Artwork, proxied from the Core    |
| `/api/control`       | `zone_id`, `control`                         | e.g. `playpause`, `stop`, `previous`, `next` |
| `/api/seek`          | `zone_id`, `seconds`, `how`                  | Seek                              |
| `/api/volume`        | `output_id`, `value`, `how`                  | Change volume                     |
| `/api/mute`          | `output_id`, `how`                           | `mute` or `unmute`                |
| `/api/settings`      | `zone_id`, `setting`, `value`                | `shuffle`, `loop` or `auto_radio` |
| `/api/select-zone`   | `zone_id`                                    | Select and remember a zone        |
| `/api/queue/play`    | `queue_item_id`, `zone_id`                   | Play from a queue item            |
| `/api/browse/search` | `query`                                      | Search                            |
| `/api/browse/item`   | `item_key`, `input`                          | Open a result or run an action    |
| `/api/browse/play`   | `item_key`                                   | Play a result                     |
| `/api/browse/back`   |                                              | Go up one level                   |
| `/api/browse/home`   |                                              | Reset the search panel            |
| `/api/bridge`        | `mode`                                       | `on` or `off`                     |
| `/api/connect`       | `host`, `port`                               | Connect to a Core directly        |
| `/api/quit`          |                                              | Shut down                         |

`how` defaults to `absolute` for seek and volume.

## Tests

```sh
go test ./...
```

The tests use mock Cores and stub commands, and need neither Roon nor a DAC.

## Adapting it

| What                         | Where                                                      |
|------------------------------|------------------------------------------------------------|
| DAC name                     | `bridge.go`, `stream_quality.go`, `roon.sh`                |
| PipeWire profile numbers     | `Enable` and `Disable` in `bridge.go`; `roon.sh`           |
| Service name                 | `roonServiceName`, `roonServiceDir` in `bridge.go`; `roon.sh` |
| Service manager              | `runService` in `bridge.go`; `roon.sh`                     |
| ALSA card path (`/proc/asound/x20` is tried first) | `findXCoreProcDir` in `stream_quality.go` |
| Preferred zone names         | `zoneHasXCore` in `main.go`                                |

## Limitations

- **No authentication.** The server binds only to `127.0.0.1` and rejects
  cross-origin requests and non-loopback host names, but any local process can
  control it.
- **daemontools support** has been tested only with stub commands.
- **Stream format ignores the selected zone.** It always describes the local
  DAC. When nothing is playing, it can show the last format in the RAAT log.
- **The `(Qobuz)` label is a guess.** It is based on link markup in the subtitle
  or absence from the first 5000 library albums, so other streaming services
  would be labelled Qobuz too.
