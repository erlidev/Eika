# eikad API

The sandbox daemon's HTTP API. It runs inside every computer container on
port 7000 and is the only way the harness reaches a computer. The Go wire
types live in `internal/eikad/api.go`; the client is
`internal/executor/sandbox`.

Every route except `GET /healthz` requires `Authorization: Bearer <token>`,
where the token is the `EIKAD_TOKEN` the harness generated for that computer.
A missing or wrong token is `401`.

Every `path` is relative to the computer root (`/home/eika` by default). An
absolute path inside the root is accepted; a path that leaves the root, by
`..` or through a symlink, is `403`. A missing path is `404`.

Errors are `{"error": "<message>"}` with a 4xx or 5xx status.

## GET /healthz

The only unauthenticated route. Returns `{"status": "ok"}`. It is the
container health check.

## POST /exec

Runs a command and streams its output.

Request:

| Field | Type | Meaning |
|---|---|---|
| `command` | string | Program to run, or the script when `shell` is set. Required. |
| `args` | string[] | Arguments. Ignored when `shell` is set. |
| `shell` | bool | Run `command` through `sh -c`. |
| `dir` | string | Working directory, relative to the root. Empty means the root. |
| `env` | string[] | Additional `KEY=VALUE` entries. |
| `timeout_ms` | number | Kill the command after this many milliseconds. Zero means no limit. |
| `stdin` | base64 string | Fed to the command. Sent up front; `/process` is the streaming route. |

Response: `200` with `Content-Type: application/x-ndjson`, one JSON object per
line, flushed as the command produces output.

| Field | Type | Meaning |
|---|---|---|
| `stream` | string | `stdout` or `stderr` on an output frame. |
| `data` | base64 string | The chunk of output. |
| `exit_code` | number | Present on the final frame of a command that ran. |
| `timed_out` | bool | The command was killed by its timeout. |
| `truncated` | bool | The command produced more than 8 MiB of output; the rest was dropped. |
| `error` | string | The command could not be started or waited for. No more frames follow. |

The command runs as the daemon's user. `EIKAD_TOKEN` is removed from its
environment, so a command inside the sandbox cannot read the daemon's token.

A command leads its own process group, and a timeout kills the whole group, so
a backgrounded grandchild cannot outlive the run or hold the output open.
Output is capped at 8 MiB per run; past that the daemon stops forwarding and
sets `truncated` on the final frame. The sandbox client turns that into an
`[eika: output truncated]` line on the command's stderr.

## GET /files?path=&max_bytes=

Returns the file's bytes as `application/octet-stream`, truncated at
`max_bytes` or at the daemon's own limit (16 MiB), whichever is smaller.
Reading a directory is `400`.

## PUT /files?path=

Replaces the file through a temporary sibling and rename, creating parent
directories. The new contents are synced to disk before the rename. Existing
file permissions are kept. A failed write leaves the old file intact. Returns
the resulting file as a file object.

| Status | Cause |
|---|---|
| `403` | The path or a symlink leaves the computer root, or the existing file is read-only (no owner write bit). |
| `400` | The target is not a regular file (a directory, for example), a parent is not a directory, or the write was canceled. |
| `413` | The body is over 64 MiB. |

## GET /stat?path=

Returns one file object.

## GET /list?path=

Returns `{"entries": [<file object>, ...]}` for the direct children of a
directory.

### File object

| Field | Type | Meaning |
|---|---|---|
| `name` | string | Base name. |
| `path` | string | Path relative to the computer root. |
| `size` | number | Size in bytes. |
| `mode` | number | Go file mode bits. |
| `mod_time` | RFC 3339 timestamp, UTC | Modification time. |
| `is_dir` | bool | Whether it is a directory. |

## GET /process

Upgrades to a WebSocket carrying one long-lived process with its standard
streams: how the harness runs a stdio MCP server in the computer. Messages
are JSON text frames in both directions.

| Field | Type | Meaning |
|---|---|---|
| `type` | string | `start`, `stdin`, `stdout`, `stderr`, `exit`, or `error`. |
| `command` | string | Program to run, on `start`. Required. |
| `args` | string[] | Its arguments, on `start`. |
| `dir` | string | Working directory relative to the root, on `start`. Empty means the root. |
| `env` | string[] | Additional `KEY=VALUE` entries, on `start`. |
| `data` | base64 string | Bytes for stdin (`stdin`), or output (`stdout`, `stderr`). |
| `exit_code` | number | The process's exit status on `exit`. Absent means 0. |
| `error` | string | Why the process could not run, on `error`. |

The client's first message is `start`, within 30 seconds of the handshake;
after it the client sends `stdin`. The daemon sends `stdout` and `stderr` as
the process writes them and, last, `exit` when it ran or `error` when it
could not (a missing program, a `dir` outside the root), then closes. A
message is at most 24 MiB, room for one whole MCP message on stdin.

Closing the socket stops the process: its stdin closes, and a process still
running two seconds later is sent SIGTERM, then SIGKILL after two more. It
leads its own process group, whatever it started goes with it, and
`EIKAD_TOKEN` is removed from its environment as it is for `/exec`.

## PUT /environment

Replaces the `KEY=VALUE` entries the daemon adds to the environment of every
process it starts from now on: `/exec` commands and `/process`
processes. A request's own `env` still wins for that request. A
process already running keeps what it had, and the daemon forgets the entries
when the container stops; the harness sets them again on every start. It is
how the harness points a restricted sandbox's processes at its egress proxy
(`HTTP_PROXY`, `HTTPS_PROXY`, `NO_PROXY`, their lowercase spellings, and
`NODE_USE_ENV_PROXY`) and stops doing so, without restarting the container.

Request: `{"env": ["KEY=VALUE", ...]}`; an empty list clears them. An entry
without `=`, with an empty key, or naming `EIKAD_TOKEN` is `400`. Response:
`204`.

## POST /checkpoint

Commits a project tree to a shadow git repository, which is how a run's file
changes are made recoverable (`design/sentry.md`, section 7). The repository is
in `/var/lib/eikad/checkpoints`, in the container's filesystem and outside the
computer root, so no path a request can name reaches it. Git runs with no
global configuration, hooks or prompts.

Request: `{"dir": "projects/app", "run": "<run id>", "label": "start"}`. `dir`
is a directory in the root, never the root itself (`400`; outside it is `403`);
`label` is `start` or `end`; `run` is letters, digits, `_` and `-` (`400`
otherwise).

Response `200`: `{"commit": "<id>", "files": 3, "skipped": 1, "took_ms": 42}`.
`files` is how many changed paths the commit holds, deletions included;
`skipped` how many changed files were over 10 MB and left out; `took_ms` how
long the checkpoint took. A git failure is `500`.

The tree's own `.gitignore` applies, and so do an exclude list of directories
package managers fill (`node_modules`, `.venv` and the like) and a nested
repository, which is left out whole. A checkpoint with no changes is an empty
commit, so every run has a start and an end commit. Checkpoints of one tree take
turns.

## POST /restore

Puts a project tree back as a checkpoint commit had it. Request:
`{"dir": "projects/app", "run": "<run id>", "commit": "<40 hex characters>"}`.
`commit` is a full commit id, as the harness recorded it from a checkpoint
response: a branch, a tag or `HEAD` is `400`, and an id the repository does not
hold is `404`. The tree is checkpointed first (label `before-restore`), every
path that differs between that and the target is brought back, reverted or, if
only the tree has it, removed, and the result is committed. A file a checkpoint
does not record (over 10 MB, ignored, in a package-manager directory, in a nested
repository) is left alone. It takes the same per-repository lock as
`/checkpoint`. Response `200`: `{"before": {...}, "restored": {...}}`, each a
checkpoint response (`files` of `restored` is the paths changed).

## POST /prune

Request `{"before": <unix seconds>}`. In every shadow repository, drops history
older than the time (the oldest newer commit becomes the root, with the commit
ids unchanged; when every commit is older, the newest is kept) and runs
`git gc --prune=now`. `204`.

## `eikad filter` (command)

Not a route: a one-shot mode of the same binary, run through `POST /exec` as
`/usr/local/bin/eikad filter`. It runs a web_fetch filter, JavaScript the
model wrote, inside the sandbox, and never listens or needs `EIKAD_TOKEN`.
It reads one JSON request from stdin and writes one JSON outcome to stdout;
it exits 1, with the reason on stderr, only when the request cannot be read.

Request:

| Field | Type | Meaning |
|---|---|---|
| `markdown` | string | The page, or the section of it the read selected. |
| `source` | string | The filter: an expression, or a function body that returns. |
| `timeout_ms` | number | Bound on the run. Default 2000. |
| `tokens` | number | Budget the answer is cut to. Default 10 000. |

The filter sees `text`, `lines`, `sections` (`{heading, level, text, index,
from, to}`), `grep(re, ctx?)`, and `code(lang?)`, read-only, and nothing else:
no network, no timers, no module loader.

Outcome:

| Field | Type | Meaning |
|---|---|---|
| `kind` | string | `ok`, `empty` (ran and selected nothing), or `error`. |
| `text` | string | The answer cut to the budget for `ok`; the message otherwise. An `empty` message is a map of the page's headings. |
| `footer` | string | For an `ok` answer that fit, its coordinate space: `[filtered: ~K of ~T tokens · … sections · N lines]`. |
| `truncated` | bool | The answer was cut to the budget. |
| `stats` | object | `sections`, `kept_sections`, `lines`, `total_tokens`, `kept_tokens`, `sandbox_ms`. |
