# Notes for maintainers

For people and coding agents changing this code. [README.md](README.md) covers
what the program does, configuration and endpoints; [PROMPT.md](PROMPT.md) has
the original requirements.

## Do not run it casually

Starting `./roon-player` or `go run .`, or running `roon.sh`, changes the PipeWire
profile of the DAC and starts or stops RoonBridge with `sudo`. It interrupts audio
on the machine, and there is no flag to disable the bridge step. Coding agents
should ask first.

Tests must not run the real commands either. Call `stubCommands` (in
`fixes_test.go`) and `setServiceDir` before using `BridgeManager` or `App.cleanup`.

## Commands

```sh
go vet ./...
go test ./...
gofmt -l *.go roon/
go build            # writes ./roon-player
```

The tests need neither Roon nor a DAC. Files in `web/` are embedded at compile
time, so rebuild after editing them.

## Constraints

- Pure Go, with all UI assets embedded in the executable. No Node.js, no
  JavaScript build step. The UI is htmx, not React, Angular or Vue.
- Keep dependencies few. The direct ones are `gorilla/websocket` and
  `golang.org/x/sys`.
- Keep the UI's deliberate choices: one search box for all sources, compact
  quality strings (`PCM 44/16`, `DSD64`), and `(Qobuz)` after Qobuz album titles.
- Keep state on the server; the UI must work with cookies disabled.
- Exit must stop RoonBridge and restore the PipeWire profile if `Enable` got as far
  as changing anything (`BridgeManager.owned`).
- Register actions that change state as POST in `routes`. Cross-origin protection
  does not apply to GET.
- `GetStatusSnapshot` blanks the token because its result is served over HTTP.
- Keep the listener on `127.0.0.1`. There is no authentication.

## Structure

- `main.go` (package `main`) owns HTTP, templates, SSE and the selected zone.
- `bridge.go` mirrors `roon.sh`. Change both together.
- `stream_quality.go` reads the local DAC state. It knows nothing about zones.
- `roon/` is the protocol client and does not depend on package `main`:
  `sood.go` (discovery), `moo.go` (framing and requests), `client.go` (state and
  services).

For protocol questions, see Roon Labs' SDK,
[node-roon-api](https://github.com/RoonLabs/node-roon-api).

## Protocol and concurrency rules

- **Do not block in a MOO response callback.** Callbacks run on the connection's
  read loop. `Browse`, `Load` and `GetImage` wait for a reply on that same loop,
  so calling one from a callback stalls until its 10-second timeout. Start a
  goroutine, as `onCoreRegistered` does for `preloadLibraryAlbums`. Incoming
  requests from the Core already get their own goroutine.
- **Callbacks receive `nil` when the connection closes.** Check for it.
- **`COMPLETE` ends a request; `CONTINUE` does not.** Subscriptions and
  `register` reply with `CONTINUE`, so their callbacks can fire repeatedly.
- **Do not call `Moo.Close` while holding `Client.mu`.** The close handler takes
  that lock.
- **Call `saveState` with `Client.mu` held** and `notifyChange` after releasing it.
- **Lock order is `App.mu`, then `Client.mu`** (see `buildViewData`).
- **SSE events are hints.** Each client has a 16-event buffer and excess events
  are dropped. The browser refetches `/ui/player`, so do not rely on every event
  arriving.

## Registration and tokens

- The extension registers as `<ExtensionID>.v2`. Changing the ID or the required
  services can make users authorize it again in Roon.
- Tokens are keyed by `<core_id>:v2`; plain `<core_id>` is the older v1 token.
- With a v1 token and no v2 authorization after 350 ms, a second connection is
  opened for transport:1. If it drops it is retried after `fallbackRetryDelay`;
  if the main connection drops, both go. Queue and browse are unavailable in that state, so
  new features that need them must check `BrowseAuthorized` or `QueueSupported`.
- `/info` is answered before authorization, and `register` stays pending until
  the user enables the extension. The UI must handle "found, not yet authorized".

## Browse

- Navigation state lives in the Core. `Client.browseHierarchy` is shared, so all
  browser tabs share one position.
- `BrowsePlay` pushes levels to reach "Play Now", then pops the same number so the
  results stay on screen. Keep `pushedLevels` accurate when changing it.
- Action matching uses English titles (`play now`, `play ...`), and category
  detection uses suffixes such as `Results`.
- Pass results through `filterAndFormatBrowseResult`, which strips Roon link
  markup, drops input prompts and adds `(Qobuz)`.

## Templates and JavaScript

- The template function map is in both `main.go` and `main_test.go`. The list of
  template files passed to `ParseFS` is too. Update both.
- The `queue` template is rendered inside the page on a full load and as an
  out-of-band swap on partial renders (`IsPartial`).
- htmx replaces `#player-container`, so element listeners must be rebound; see
  `bindSliders`. It tracks bound elements in a `WeakSet`, since htmx copies
  attributes between elements with the same id. Refreshes are skipped while a slider is being dragged.
- Everything in `web/` is served under `/static/`. Put nothing private there.

## Tests

`main_test.go` has an end-to-end test against a mock Core: registration, zones,
queue, search, zone persistence and quality formatting. `fixes_test.go` covers
request checks, the bridge commands, the v1 fallback and token handling.
Discovery, main-connection reconnection and the JavaScript are not covered. When adding a Core
request, add a case to the mock's `switch`; unhandled requests get no reply.

## Known issues

- The `(Qobuz)` label is inferred. Other streaming services would be labelled
  Qobuz, and only the first 5000 library albums are considered.
- Stream quality describes the local DAC whatever zone is selected.
- daemontools support has been tested only with stub commands.
