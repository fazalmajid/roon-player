# Prompts

The prompts used to write this program, recovered from local Gemini CLI and
Antigravity CLI history. Wording and typos are unchanged. In the pasted log, the
host name, Core ID and Core address are replaced by `<host>`, `<core-id>` and
`<core-ip>`. Slash commands and tool metadata are omitted. Dates are from 2026,
with times as recorded by the tools.

`@node-roon-api` in the prompts refers to a local clone, not included in this
repo, of Roon Labs' official SDK:
<https://github.com/RoonLabs/node-roon-api>.

## Building the program

Antigravity CLI, conversation `739dcb3a-34f3-4d06-972c-5ef3bd4ef095`. The
model selected at the start was Gemini 4 Argon (Medium).

### 1. Initial request (28 October, 23:47)

> Read @node-roon-api/ to understand the official Roon API, then build a Go webapp. When it is launched, it will start a web server on a random port, then open a browser window to it. At the same time, it will use the commands from @roon.sh to start the Roon bridge. The web server will provide a player UI built on top of Svelte or HTMX, all JS/HTML/CSS assets should be embedded in the Go program. At the end, it should disable roon bridge.

### 2. Core found but not shown (28 October, 23:57)

> It detects the Roon Nucleus in the logs, but the UI does not reflect that:

```
<host> ~/projects/roon>./roon-player 
2026/10/28 23:55:24 Roon Web Player listening on http://127.0.0.1:41581
2026/10/28 23:55:24 Discovered Roon Core <core-id> at <core-ip>:9330
2026/10/28 23:55:24 Roon mode: xCORE (id=103) set to off profile, RoonBridge started
^C2026/10/28 23:56:42 Received signal interrupt, shutting down...
^C^C^C^C^C2026/10/28 23:56:47 Stopping Roon Core connections and disabling RoonBridge...
2026/10/28 23:56:47 PipeWire mode: xCORE (id=103) restored to analog-stereo, RoonBridge stopped
<host> ~/projects/roon>./roon-player
2026/10/28 23:56:51 Roon Web Player listening on http://127.0.0.1:34689
2026/10/28 23:56:51 Discovered Roon Core <core-id> at <core-ip>:9330
2026/10/28 23:56:51 Roon mode: xCORE (id=103) set to off profile, RoonBridge started
^C2026/10/28 23:57:05 Received signal interrupt, shutting down...
^C^C2026/10/28 23:57:10 Stopping Roon Core connections and disabling RoonBridge...
2026/10/28 23:57:10 PipeWire mode: xCORE (id=103) restored to analog-stereo, RoonBridge stopped
<host> ~/projects/roon>
```

### 3. Follow-up (28 October, 23:59)

> FWIW, the default browser launched has cookies disabled

### 4. Stream quality, queue and search (29 October, 00:19)

> The player UI should show the stream quality parameters (sample rate and depth). It should also show the queue at the bottom of the UI. We also need a UI to search content and play it

### 5. Single search box (29 October, 00:42)

> Having one search box per Library/Qobuz/etc is very clunky. There should be a single text box that searches everything.

### 6. Compact quality, Qobuz label, saved zone (29 October, 00:51)

> For quality, just display "PCM 44/16" or "DSD64" to maximize information density. For albums on Qobuz, add a "(Qobuz) after the title. Remember the last selected audio zone wherever you persist the authorization, in ~/.config/roon-web-player if not done today.

## Earlier attempts

All on 28 October.

**Gemini CLI, session `b53af477`, 21:55.** This request was cancelled:

> Get the Roon API code from https://github.com/roonlabs/roon-extension-web-testapp and build a Go webapp that starts the Roon bridge service (see @~/bin/roon.sh), launches the browser and uses the API to view and control playback. When the app exits, shut down the roon bridge.

A second prompt followed at 21:56. The session was cancelled during a web search,
before it wrote any code:

> Do not use any Node.js, reverse engineer the API from the Node SDK, the webapp must be pure Go with all assets for the UI embedded in the executable

**Gemini CLI, session `21897b62`, 23:23, sent again at 23:24.** Only the prompt
log was found, so the outcome is unknown:

> Get the Roon API code from @node-roon-api, reverse-engineer the API from it, then build a Go webapp that starts the Roon bridge service (see @~/bin/roon.sh), launches the browser and uses the API to view and control playback. When the app exits, shut down the roon bridge. Use svelte for the UI, or HTMX, not React or Angular or Vue.

**Antigravity CLI, conversation `5070bb4f-81f0-423e-b94a-4151be170b6f`, 23:41.**
Same text as prompt 1. No closing summary was recorded, and the prompt was
submitted again in the conversation above.
