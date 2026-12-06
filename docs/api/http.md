# HTTP API

The harness serves one JSON API under `/api`. Bodies are JSON with
`snake_case` fields, times are RFC 3339 in UTC, and identifiers are the 20
character base32 strings `store.NewID` produces. The Go wire types live in
`internal/server`, one file per resource; the TypeScript mirrors live in
`web/src/api/`.

## Authentication

Every route under `/api` requires a bearer token:

```
Authorization: Bearer <token>
```

The token is a sign-in session's (from the routes below) or the optional
`EIKA_AUTH_TOKEN`. Exempt: the health routes, `GET /api/auth/status`,
`POST /api/auth/setup`, `POST /api/auth/login`,
and `GET /oauth/client-metadata.json`.
Only the WebSocket, `GET /api/events`, also accepts `?token=`.

A wrong, missing, or expired token is `401` with a `WWW-Authenticate: Bearer`
header.

## Errors

Every failure has one shape:

```json
{"error": {"code": "not_found", "message": "read computer w1: not found"}}
```

| Code | Status | Meaning |
|---|---|---|
| `invalid_request` | 400 | The request was malformed, missing a field, or named something the API will not accept. An unknown JSON field, or a JSON body that is not valid UTF-8, is malformed. |
| `unauthorized` | 401 | The bearer token was missing, wrong, or expired, or a sign-in password was wrong. |
| `not_found` | 404 | The addressed computer, session, entry, run, question, provider, model, MCP server, elicitation, or pending authorization does not exist. |
| `conflict` | 409 | The request collides with the current state: a duplicate name, a second run on a session, a computer that is not running or could not be started, a harness already set up, no model to run on, or a stored credential the harness can no longer open. |
| `too_large` | 413 | A JSON request body is over its 1 MiB bound. |
| `internal` | 500, 503 | The harness failed (500). The message is always `internal error`; the detail is in the harness log. A memory route answers 503 with a plain message when memory cannot be judged right now (see Memory), and a skills route when skills cannot be (see Skills). |

## Health

| Method | Path | Response |
|---|---|---|
| GET | `/healthz` | `{"status":"ok"}`. The container health check. |
| GET | `/api/healthz` | The same, under the prefix the frontend uses. |

## Sign-in

Eika has one user and one password, chosen in the guided setup. Signing in
exchanges it for a session token that lasts 30 days.

### `GET /api/auth/status`

No token needed. `200` with `{"password_set": boolean}`: false until setup has
chosen the password, which is how the UI decides between setup and sign-in.

### `POST /api/auth/setup`

No token needed. `{"password": string}`, at least 8 characters. Sets the
password of a harness that has none and signs in. `201` with a `SignIn`. `409`
once a password exists, so setup can be claimed once. It does not create the
`home` computer, which the harness makes on its own when it starts.

### `POST /api/auth/login`

No token needed. `{"password": string}`. `200` with a `SignIn`; `401` for a
wrong password; `409` before setup. Attempts are checked one at a time.

### `POST /api/auth/logout`

Ends the session whose token the request carries. The API token is not a
session and stays valid. `204`.

### `PUT /api/auth/password`

`{"current_password": string, "new_password": string}`. Replaces the password,
ends every session, and signs this browser in again: `200` with a `SignIn`.
`400` when the current password is wrong or the new one is too short.

### SignIn

| Field | Type | Meaning |
|---|---|---|
| `token` | string | The bearer token to send from now on. |
| `expires_at` | time | When it stops working. |

## Computers

A computer is one sandbox container with a volume of its own at its root,
`/home/eika` in the default image. Any holder of the sign-in token reaches
every computer; the harness has one user and a computer has no owner.

The `home` computer holds the user's durable files. No request creates,
changes or removes it: the harness makes it on every start, whether or not
setup was ever called, and tries again until the Docker daemon and the sandbox
image are there. Until then it is listed with the state `creating`, and `GET
/api/system` says what is missing. Its volume outlives any container made for
it. A run in it starts it when the idle stopper has stopped it. Its limits and
egress are the `sandbox_limits` and `sandbox_egress` settings (see
`PUT /api/settings`), and the only route here is the list. A session opens in a
computer through the home session.

### `GET /api/computers`

`200` with `{"computers": [Computer]}`, oldest first, the `home` computer
among them.

### Computer

| Field | Type | Meaning |
|---|---|---|
| `id` | string | The computer id. It names the container and the volume as well. |
| `name` | string | What the user calls it. |
| `image` | string | The image the container runs. |
| `state` | string | `creating`, `running`, `stopped`, or `gone`. |
| `container_id` | string, optional | The Docker container id. |
| `sandbox` | Sandbox | What the container may consume and reach. A computer from before sandboxes has no limits and public egress. |
| `home` | boolean | The computer that holds the user's durable files. Exactly one computer has it, once the harness has recorded it. |
| `created_at`, `updated_at` | time | When it was made and last changed. |

### Sandbox

| Field | Type | Meaning |
|---|---|---|
| `limits` | `{"cpus": number, "memory_mb": number, "pids": number}` | Zero is no limit. `cpus` is a fraction of cores from 0.01 to the host's; `memory_mb` is MiB from 64 to the host's memory, with no swap beyond it; `pids` counts processes and threads, from 32 to 4194304. |
| `egress` | `{"mode": string, "allow": [string]}` | `public` reaches public hosts through the egress proxy. `allowlist` reaches only the hosts `allow` names through the proxy. Computers use the internal sandbox network when egress control is available. `none` is the internal network with nothing allowed. `allow` holds at most 200 patterns, each a host name (`github.com`), a wildcard for every name below one (`*.github.com`), or an IP address; they are stored lowercase without repeats, and kept whatever the mode. |

## Sessions

A session is a tree of entries in one computer, with a head the next run
continues from. A chat is a session with no computer: its runs have no files
or commands, and offer the model only the tools that need no computer.

### `GET /api/home`

Returns the local home session and its head in the same shape as
`GET /api/sessions/{id}`. Returns `404` if the session does not exist.

### `GET /api/sessions`

`?computer_id=<id>` narrows the list; without it every session is returned.

`200` with `{"sessions": [Session]}`, oldest first.

### `GET /api/sessions/{id}`

`200` with `{"session": Session, "head": Entry | absent}`.

### `PATCH /api/sessions/{id}`

Renames, pins, or archives a session. An archived session runs like any
other; archiving is filing only.

| Field | Type | Meaning |
|---|---|---|
| `title` | string | Renames it. Trimmed; empty or past 200 characters is `400`. A session renamed while untitled is no longer named after its first message. |
| `pinned` | boolean | Lists it before its siblings. |
| `archived` | boolean | Sets it aside under an Archived heading. |

An absent field is left alone. `200` with the `Session`, `404` when there is
none. It publishes `session.updated` on `global`.

### `DELETE /api/sessions/{id}`

Aborts the session's run, then deletes it and its entries. `204`. The home
session cannot be deleted: the route returns `409` without stopping its run.

### `GET /api/sessions/{id}/outline`

Every entry of the tree, without payloads: what the session tree panel draws.

`200` with `{"session_id": string, "head_entry_id": string, "nodes": [Node]}`,
where a `Node` is
`{id, parent_id?, kind, preview, resumable, created_at}`.

`resumable` is whether a run can continue from that entry: the path down to it
leaves no tool call unanswered and the entry is not a preamble. It is false
for every preamble, for an assistant entry whose tool calls are still out,
and for a tool result that is not the last of its set. The
head route refuses those entries, so a client offers no branch from a node
that is not resumable.

### `GET /api/sessions/{id}/path`

The branch from the root to the head, which is the conversation the model
sees.

`200` with `{"session_id": string, "entries": [Entry], "messages": [Message]}`.
`messages` is the conversation the entries stand for, in order: each
`compaction` entry replaces the messages before it with a user message that
carries its summary and has `"summary": true`, followed by the ones it kept.

### `GET /api/sessions/{id}/image-sources`

Where hosts first appeared in the session: the local destination index that
Sentry keeps. The UI loads a remote image in model output only when its host's
source is `user`, `search` or `content`. Query: `host`, repeated, at most 50
(`400` beyond that).

`200` with `{"session_id": string, "sources": {host: source}}`, keyed by the
hosts as sent. `source` is `user`, `search`, `content` or `model`; a host with
no record, and a string that is not a host, is `model`. `404` for no session.

### `GET /api/halt`

Whether Eika is halted. Returns `200` with `halted` (boolean) and, while halted,
`at` (RFC 3339) and `reason` (string, may be absent). The state is stored, so it
survives a restart.

### `POST /api/halt`

Halts Eika. Body `{"reason": string}`, the reason optional and at most 200 bytes
(`400` otherwise). Every tool call is denied from then on, with a reason the
agent can act on, and no run starts (a message to a session returns `409`). Every
running run, home and subagent, is aborted before the response returns. One push
goes out through the ntfy topic, if there is one, and a `halt.state` event is
published. Halting a halted Eika changes nothing. Returns `200`, as `GET
/api/halt`. The audit log gets a `halt` row.

### `POST /api/halt/resume`

Clears the halt. Runs start again; the ones that were aborted stay aborted.
Returns `200`, as `GET /api/halt`, and writes a `resume` audit row. Resuming
a running Eika changes nothing.

### `GET /api/guard`

`200` with `{"status": "unknown" | "up" | "down"}`. The state is the last
screening outcome since the server started. The first outcome sends no push.
A cancelled call does not change the state.

### `GET /api/blocked-hosts`

Returns `{ "hosts": ["example.com"] }`, sorted by host. These exact hosts are
blocked from sandbox egress.

### `POST /api/blocked-hosts`

Adds an exact host from `{ "host": "example.com" }`. Host names are normalized.
Returns 204, or 400 for an invalid host.

### `DELETE /api/blocked-hosts/{host}`

Removes an exact host. Returns 204, including when the host was not listed.

### `GET /api/trusted-sources`

Returns `200` with `hosts`, an array of exact normalized hosts.

### `POST /api/trusted-sources`

Takes `{"host": "example.com"}` and returns `204`. Hosts exclude schemes,
ports and paths. IDNs use ASCII and IP addresses use their canonical form.
Subdomains are separate. Adding a host again has no effect.

### `DELETE /api/trusted-sources/{host}`

Removes a host and returns `204`. Removing a host again has no effect.

### `POST /api/withheld/{id}/trust`

Trusts the web host of that entry and returns `204`. A non-web entry returns
`400`, and a missing entry returns `404`. Trusted suspect text remains in the
result and is recorded in the withheld list.

### `GET /api/withheld`

Text that ingest removed from a tool result or a subagent's report, newest first
(`at`, then `id`). Returns `200` with `withheld` (array) and optional
`next_before` (string). `limit` (1 to 100, default 50) and `before` (a cursor, as
for the entries of a session) work as they do there; a cursor must name a row.
An empty page has an empty array and no cursor. Each row is `{id, at, source,
source_name, session_id, run_id, call_key, text, score}`. `source` is `web_fetch`,
`web_search`, `report` (a subagent's report or question; `session_id` is the
child) or `plugin`. `source_name` is the URL, query or tool. `score` is the highest
score among the removed windows. `call_key` is `<session id>:<tool call id>` and
is empty when there is no tool call, so a tool card in that session finds its
rows by it. Rows outlive their session.

### `GET /api/withheld/{id}`

Returns `200` with one row, as above, or `404`.

### `GET /api/sessions/{id}/entries`

Returns `200` with `session_id` (string), `entries` (Entry array), and optional
`next_before` (string). Entries are in write order across all branches. The first
page has the newest entries. `limit` defaults to 50 and must be an integer from
1 to 100. Pass `next_before` as `before` to get the preceding page. A cursor
must name an entry in this session. It must be nonempty UTF-8, contain no NUL,
and be at most 1024 bytes.
Malformed query encoding, invalid or repeated parameters and unknown
parameters return `400`; a missing session returns `404`. An empty page has an
empty array and no cursor. New appends do not change earlier pages.

### `POST /api/sessions/{id}/head`

`{"entry_id": string}`. Moves the head to one of the session's own entries, so
the next run continues from there and the tree branches in place. An empty
`entry_id` clears the head, so the session starts again from its root.

`200` with the `Session`. `409` while a run is going; `404` when the entry is
not the session's; `400` when the entry is not `resumable`: preambles are not branch points,
and a path with unanswered tool calls is a conversation no endpoint accepts.

### `GET /api/sessions/{id}/context`

The session's next model request, assembled by the same code a run uses:
the request a run started now would send, with the run's new message still
to be appended. `?model=<name>` names the model the run would request, as a
message does. The MCP tools are those the servers last listed; a preview
connects nothing. `200` with a ModelContext. `400` for a
model that does not exist.

### `GET /api/sessions/{id}/calls`

The records of the session's model calls: one per call a run made that
returned a response. `200` with `{"session_id": string, "calls":
[ModelCall]}`, oldest first. The records go with their session.

### `GET /api/sessions/{id}/calls/{call_id}`

One recorded call, in the shape of the preview: its sections, tool schemas,
and parameters as it sent them, and its messages rebuilt from the session's
path down to the entry the call's conversation ended at. `200` with a
ModelContext that has `call`; `404` for a record of another session.

### ModelContext

| Field | Type | Meaning |
|---|---|---|
| `sections` | array | The system prompt by section, in order: `{kind, text, tokens}`. `kind` is `base`, `instructions`, `preamble` or `memory`; `memory` is the home session's memory section, which ends the stored preamble and is listed apart (the texts still join to the same bytes). The system prompt is the sections' texts joined by a blank line. |
| `tools` | array | The tool schemas sent: `{name, description, schema, source, tokens}`, where `source` is `builtin` or `mcp`. |
| `messages` | array | The conversation as the provider receives it: no `metrics`, and `reasoning` and `reasoning_items` only when the model preserves thinking. |
| `message_tokens` | number | The estimated size of the messages. |
| `message_sizes` | number array | The estimated size of each message, in the order of `messages`. |
| `parameters` | object | `{model, sampling, thinking_switch, preserve_thinking, image_input}`: the endpoint's identifier of the model, the sampling parameters sent (a Sampling), the model's thinking switch, whether earlier reasoning is replayed, and whether images are sent (without it each message's images are a note in its text). |
| `sources` | object | The layer each parameter came from, keyed `model`, `thinking_switch`, `preserve_thinking`, `image_input`, and `sampling.<parameter>`. |
| `dropped_effort` | string, optional | A reasoning effort the configuration chose that the model does not offer, which is not sent. |
| `call` | ModelCall, optional | The record this is; absent for the next request. |
| `context_window` | number | The effective window, in tokens: what the request and its answer must fit in. For a recorded call, the window it was judged against. 0 when no model is configured, or a recorded call kept none and its model is deleted. |
| `breakdown` | Breakdown | Where the request's tokens go, part by part. |
| `prediction` | object, optional | `{tokens, method}`: what the token counter expects the next request to cost and how it knows (`exact`, `anchored` or `estimated`). Absent for a recorded call, whose own is on `call`. |

The `tokens` of a section and a tool, `message_tokens` and `message_sizes` are
the agent's planning estimates, four bytes to a token and a picture one token
per 750 pixels; the loop places a compaction cut with them. A client shows
`breakdown`, which counts every part with the endpoint's own tokenizer where it
has one.

### Breakdown

Each part is tokenised on its own, and nothing is scaled to make the parts add
up to the whole: what they leave unexplained is `remainder`, the cost of the
template and the formatting around them.

| Field | Type | Meaning |
|---|---|---|
| `sections` | array | The size of each system prompt section, in the order of `sections`: `{kind, tokens, approximate}`. |
| `tools` | array | The size of each tool definition, in the order of `tools`: `{name, tokens, approximate}`. Where the endpoint can render a request, a tool is what the template adds when it is added to the tools before it, so the sizes add up to what the whole list costs and the first carries the template's wrapper around the list. Otherwise it is the definition as JSON text and `approximate` is set. |
| `messages` | array | The size of each message, in the order of `messages`: `{tokens, approximate, reasoning_tokens}`. `tokens` is its text, its tool calls and its pictures; `reasoning_tokens` is the replayed reasoning counted apart, absent when the message sends none. |
| `parts` | number | The sum of every part, replayed reasoning included. |
| `prompt_tokens` | number or null | The size of the whole request the parts fall short of: the call's measured prompt for a recorded call, or for the next request its prediction when that is `exact`. `null` when there is none, never `0` in its place. |
| `prompt_source` | string, optional | `measured` or `predicted`. Absent exactly when `prompt_tokens` is `null`. |
| `remainder` | number or null | `prompt_tokens` less `parts`: what the template and formatting cost. It is negative when the parts add up to more than the endpoint counted, which says a part was counted wrongly, and it is never clamped. `null` exactly when `prompt_tokens` is. |

`approximate` is set on a part that is not the endpoint's own tokenisation of
it: estimated from bytes where the endpoint tokenises nothing (or the time to
count ran out), a picture whose size was never measured, or a tool sized as
JSON text. Pictures are not counted by any tokenizer route, so a request with a
picture is never `exact` and its remainder includes what the picture's estimate
gets wrong.

### `GET /api/sessions/{id}/prediction`

What the session's next request is expected to cost, for the status bar's
meter: the size of the request `GET /api/sessions/{id}/context` describes,
without the request. `?model=<name>` names the model, as there. `200` with
`{"model": string, "tokens": number, "method": string, "context_window":
number}`: the model's name, the expected prompt size, how it is known (`exact`,
`anchored` or `estimated`), and the model's effective window. `409` when no
model is configured; `400` for a model that does not exist.

### ModelCall

| Field | Type | Meaning |
|---|---|---|
| `id` | string | The record id. |
| `session_id` | string | The session. |
| `run_id` | string | The run that made the call: a `Run`'s id. |
| `entry_id` | string, optional | The session entry the call's conversation ended at. |
| `model_id` | string, optional | The model, absent once it is deleted. |
| `model` | string | The model's name when the call was made. |
| `message_tokens` | number | The estimated size of the messages sent. |
| `prompt_tokens`, `completion_tokens`, `total_tokens`, `cached_tokens` | number or null | What the endpoint measured for the call: the prompt (the cached part included), everything generated (reasoning included), the total it stated, and the part of the prompt it served from its cache. They are `Usage`'s `input_tokens`, `output_tokens`, `total_tokens` and `cached_tokens` in `docs/api/events.md`. `null` when the endpoint did not state a count, never `0` in its place. |
| `prefilled_tokens` | number or null | The part of the prompt the endpoint processed: the count it states, else the prompt less the cached part. `null` when neither is known. |
| `reasoning_tokens` | number or null | The part of the completion that was reasoning. |
| `reasoning_source` | string, optional | Where `reasoning_tokens` came from: `reported` by the endpoint, or `tokenised` from the reasoning text, which approximates what the model generated. Absent exactly when the count is `null`. |
| `predicted_prompt_tokens` | number or null | What the token counter expected the prompt to be before the call. `null` for a call made before predictions were recorded. |
| `prediction` | string, optional | How the prediction was reached: `exact`, `anchored` or `estimated`. Absent with `predicted_prompt_tokens`. |
| `drift` | number or null | `predicted_prompt_tokens` less `prompt_tokens`; `null` unless both exist. Any drift on an `exact` prediction is a bug. |
| `context_window` | number or null | The window the call was judged against; `null` when the model had none configured. |
| `endpoint` | string, optional | The provider's name when the call was made. |
| `queue_ms`, `slot` | number or null | Milliseconds the call waited for a lease on its pool (summed over its attempts, so a call that was preempted and queued again counts both waits), and the server's own slot number that the request named (`id_slot`). `slot` is `null` for a call that named none: one to an endpoint that takes no slot hints (anything but a llama.cpp server with several slots on which the slot affinity check passed), and one recorded before the queue existed. |
| `class`, `priority`, `agent` | string, optional | Attribution. `priority` is what the call asked for: `interactive`, `foreground`, `background` or `maintenance`. `class` is the model class the run was resolved from and is absent for a run that named its model. `agent` is the session's agent name and can be absent on old records. |
| `prefill_ms`, `decode_ms` | number or null | Milliseconds the endpoint took to read the prompt (as it stated it) and to generate (its own measure, else the harness's from the first token). `null` when nothing measured them. |
| `created_at` | time | When the call returned. |

### Session

Identity and lifecycle fields are read-only on the existing session routes.
Old user sessions remain available as routines.

| Field | Type | Meaning |
|---|---|---|
| `id` | string | The session id. |
| `computer_id` | string, optional | Where its runs act. Absent for a chat. |
| `title` | string | What the user calls it, or the placeholder of an untitled session until its first run names it. |
| `owner` | string | Storage owner key; `local` for the local user. |
| `agent` | string, optional | Agent definition name. |
| `name` | string, optional | Handle; unique per owner for home, per parent for subagents. |
| `project_id` | string, optional | Associated project. |
| `parent_session_id` | string, optional | Delegating session. |
| `state` | string | `idle`, `running`, `waiting`, `failed` or `cancelled`. |
| `brief` | string, optional | Initial brief. |
| `result` | string, optional | Latest report. |
| `waiting_reason` | string? | Code-owned reason while a subagent waits; absent when empty. |
| `last_active_at` | timestamp | Last lifecycle activity in UTC. |
| `kind` | string | Session kind: `home`, `subagent` or `routine`. |
| `head_entry_id` | string, optional | The entry the next run continues from. |
| `tools` | string array | The tools the next run offers the model, sorted: the agent definition's fixed built-in list; until its next compaction, its snapshot may pin a shorter one, which the context preview shows. |
| `pinned` | boolean | Listed before its siblings. |
| `archived` | boolean | Set aside under an Archived heading; it runs like any other. |
| `created_at`, `updated_at` | time | When it was made and last changed. |

### Entry

Preamble and notice entries carry `text` and an empty `message`. Their text is
stored without changes. Channel is independent of the message payload.

| Field | Type | Meaning |
|---|---|---|
| `id` | string | The entry id. |
| `parent_id` | string, optional | The entry it follows. |
| `run_id` | string, optional | The agent turn that wrote the entry. Older entries and entries outside a turn can omit it. |
| `channel` | string, optional | Source or destination channel, absent when unset. |
| `text` | string, optional | Preamble or notice text, including empty text. |
| `question` | object, optional | On a notice a subagent's question made: `{name, agent, question_id, question, options?, allow_free_text}`. `text` stays the model-facing text. |
| `seq` | number | Write order within the session. |
| `kind` | string | `user`, `assistant`, `tool_call`, `tool_result`, `system`, `event`, `compaction`, `preamble` or `notice`. |
| `created_at` | time | When it was written. |
| `message` | object | The provider message the entry holds. Empty for kinds that hold no message. |
| `compaction` | object, optional | On a `compaction` entry: `summary`, `kept`, `tokens_before`, `tokens_after`, `reason` (`manual`, `idle`, `threshold`, or `overflow`), `usage`, and, on a home session's compaction, `board_as_of` (RFC 3339 time its subagent board was read). The model reads the summary and the last `kept` messages before the entry in place of the conversation before it. |

A user message can include `context`: the block the model reads after the
message's text, which states the time it was sent and, in the home session, its
channel and any notices it delivers (one `notice:` line each, later lines of a
notice indented by two spaces). It is not what the user wrote, so a client
shows `content` and not `context`. Messages
stored before the field existed lack it. A home user message that delivers
notices also has `notices`, the ids of those notice entries; a background turn
that delivers notices sends a user message with empty `content` and only its
`context`, which a client does not show.

A provider message can include `reasoning` on an assistant entry whenever the
endpoint streamed it. The session view shows it apart from the answer; Eika
replays it to the provider only when `preserve_thinking` is on. An entry of a
provider speaking the Responses API also holds `reasoning_items`: the reasoning
items the endpoint returned, each exactly as it sent it (a hosted API's carry
encrypted content), which a later request sends back as they are. A client
does not read them; entries made before the field existed lack it. An assistant
message can also include `metrics` with `run_id`, turn `usage`, last-call
`context`, `generation_ms`, `context_window`, and an optional `timings`
(`docs/api/events.md`). This UI metadata restores the context view and the
answer's generation speed after replay, and is never sent to the provider. A tool call's
`arguments` is normally an object. If a model returns malformed JSON, it is a
string with the exact malformed text, and the tool call has
`arguments_malformed: true`. The marker is absent for valid JSON, including a
valid top-level JSON string. A tool call whose arguments `encoding/json` would
not write back as the bytes the model sent (whitespace, a key order, `&` in a
command) also has `arguments_text`, their exact text, which Eika sends to the
model so that a prompt cache sees the same bytes on every request; a client
reads `arguments`. A reasoning item that would change is stored as a string
holding its exact text. A tool call's `id` is Eika's own, unique in the
session, and is what events and the `tool_call_id` of its result carry. Its
`wire_id` is the id the model server gave it, kept only so a later request can
send it back as the server knows it, and is absent on a call stored before Eika
minted ids, whose one `id` is both. A user message can include `images`, each
`{"media_type": string, "data": string, "width": number, "height": number}`:
the picture as the model is sent it, `image/png` or `image/jpeg`, base64
encoded, with its size in pixels. `content` is absent on a message of images
alone.

## Runs, queues, and questions

One session runs at most one agent run at a time. A run outlives the request
that starts it: the response says it began and everything after that arrives
on the event stream.

### `POST /api/sessions/{id}/messages`

| Field | Type | Meaning |
|---|---|---|
| `text` | string | The message. Required unless `images` holds at least one image. |
| `images` | array | Pictures attached to the message, each `{"data": string}`: a PNG, JPEG, GIF, or WebP file, base64 encoded, of at most 20 MiB and 50 megapixels. At most 10. |
| `mode` | `run`, `steer`, or `follow_up` | What to do with it. Empty means `run`. |
| `model` | string | Must be empty. The agent class selects the model. A nonempty value is `400`. |

- `run` starts a run from the session's head. `409` when one is already going,
  except a background turn of the home session that delivers notices, which
  nobody started from a client: the message steers it instead, and the
  response is that run.
- `steer` joins the run in progress as soon as the running tool call
  finishes, before the next model call.
- `follow_up` waits until the current turn ends and then starts the next one.
- `steer` and `follow_up` are `409` when the session has no run in progress.
  Either raises the run's next model calls to the `interactive` priority, so a
  background home turn the user joins answers as quickly as one they started.

Each image is turned upright by its EXIF orientation, fitted within 1920 by
1080 pixels (1080 by 1920 upright) with a Catmull-Rom filter, stripped of its
metadata, and stored as a PNG, or a JPEG for a photo; a JPEG that needs none
of that keeps its compressed data. An animated GIF is its first frame. Only a
model with `image_input` takes images: steering or a follow-up is checked
against the running model.

`202` with the `Run`. `400` for no text and no images, an unknown mode, a
model that does not exist, an image the harness cannot read (the message names
which, counting from 1), more than 10 images, or images for a model without
`image_input`; `413` for a body over 64 MiB; `409` for a subagent's session
(Eika messages its subagents through its tools), when no model is
configured, or when the session's computer could not be started: a run starts a
computer the idle stopper stopped, and in the `home` computer, when its
container is gone, makes the container again over the same volume. A chat has no computer, so it runs
whenever a model is configured.

### `GET /api/sessions/{id}/run`

What the session is doing and what is waiting for it.

| Field | Type | Meaning |
|---|---|---|
| `session_id` | string | The session. |
| `active` | boolean | A run is going right now. When false, `run` is the last one that finished, if there was one. |
| `run` | Run, optional | The run. |
| `pending_steering` | QueuedMessage array | Steering messages the run has not delivered yet, oldest first. |
| `pending_follow_ups` | QueuedMessage array | Follow-up messages waiting for the turn to end. |
| `questions` | Question array | Questions of this session that a run is blocked on. |
| `elicitations` | Elicitation array | What MCP servers asked the user during this session's tool calls, which wait on an answer, oldest first. |

Accepted queue messages remain in these arrays after a run aborts or fails.
The next run on the session receives them. A QueuedMessage is `{"text":
string, "images": number}`: its text and how many images it carries.

### `POST /api/sessions/{id}/compact`

| Field | Type | Meaning |
|---|---|---|
| `instructions` | string | What the summary should focus on, added to the prompt as `Additional focus:`. At most 64 KiB. |
| `model` | string | The name of the model that writes the summary, as for a message. |

Summarizes the older part of the conversation now, as Pi's `/compact` does,
whatever its size: about `keep_recent_tokens` of the newest messages stay and
the rest is replaced by a summary (the `compaction` setting). The home session
keeps whole turns from a user message on, up to 15% of its model's window and
at least the newest turn, and splits a newest turn larger than that. An agent
session's compaction also rebuilds its snapshot: the preamble, and the base
prompt and tools of its definition as they are now, and for the home session
the memory section read at that moment (kept from the previous snapshot when the
model's counter cannot count it exactly). It is a run of
its own, which the event stream reports with `compaction.start` and
`compaction.end` and no turn events; queued messages wait for the next run.

`202` with the `Run`. `409` for a subagent's session, when a run is going,
when the computer could not be started, or when the conversation has nothing
older than what a compaction keeps. A compaction that fails ends the run in
`error`, with the conversation as it was.

### `POST /api/sessions/{id}/cancel`

Stops a subagent's current assignment through the lifecycle service, which holds
it from before its run exists until its report is kept, so it works whenever the
state is `running` or `waiting`. No body. The subagent ends `cancelled` and stays
resumable; a subagent with nothing to stop is returned unchanged. It publishes
`session.updated` on `global`.

`200` with the `Session`. `404` when there is none. `409` when the session is
not a subagent.

### `POST /api/runs/{id}/abort`

Cancels the run and waits for its goroutine to stop. `200` with the final
`Run`. Aborting a subagent's run records the subagent `cancelled`; it stays
resumable. A run row left `running` by a harness restart is recorded as aborted;
a run that already finished is `409`; an unknown run is `404`.

### `GET /api/runs/{id}/checkpoints`

The checkpoints `eikad` took of the run's project tree (`design/sentry.md`,
section 7): `{"checkpoints": [{"label", "at", "files", "skipped", "took_ms"}],
"restorable": true, "undoable": false}`, oldest first. `label` is `start`, `end`,
and, after a restore, `before-restore` and `restore`. `restorable` says a
`start` checkpoint exists; `undoable` that a restore of this run can be undone.
A run outside a project has none, and an unknown run is an empty list.
Checkpoints older than 30 days are deleted daily, with the history behind them.

### `POST /api/runs/{id}/restore`

Request: `{"target": "start"}` puts the run's project tree back as it was when
the run started; `{"target": "undo"}` puts it back as it was before the run's
latest restore. The commit is read from the run's own checkpoint rows, so a
request cannot name one. The tree is checkpointed first (`before-restore`), the
restore is committed (`restore`), and the computer is started if it is stopped.
Paths a checkpoint records are brought back, reverted or, if the run added them,
deleted; files it leaves out (over 10 MB, ignored by `.gitignore`,
package-manager directories, nested repositories) are not touched. `200`
`{"files": 3}`: how many paths changed. `404`: the run has no such checkpoint
(or it was pruned); `409`: the run, or another run of its session, is going;
`400`: another target.

Before serving requests after a restart, sessions get an error result for each unanswered tool call: "Eika restarted while this ran;
its outcome is unknown. Check before retrying." Interrupted children become
`idle`, with no waiting reason, and home gets a notice naming each child.
An interrupted home reply also gets a notice. Startup recovers missing report
notices. Recovered notices wait for the next home turn, from a user message or
a later new report. Children resume only through `subagent_message`. Converted routine sessions get missing results but no agent notice or state
change. No response or event shape changes.

### `POST /api/questions/{id}/answer`

`{"answer": string}`. Delivers the answer to the `ask_user` call that is
waiting for it; the run continues at once. `204`.

`404` when no run waits on that question, which is also what an already
answered or abandoned question gives. `400` when the answer is empty, or is
not one of the question's options and the question does not allow free text.

### `GET /api/tools`

Every tool a run can offer the model, sorted by name: what a session's tool
choice picks from.

`200` with `{"tools": [Tool]}`, where a `Tool` is:

| Field | Type | Meaning |
|---|---|---|
| `name` | string | What the model calls it, and what `PUT /api/sessions/{id}/tools` takes. |
| `description` | string | What the model is told it does. |
| `needs_computer` | boolean | It acts on files or processes, so a chat never offers it. A `stdio` MCP server's tools do. |
| `server` | string, optional | The MCP server whose tool it is. Absent for a built-in tool and for `mcp_list_resources` and `mcp_read_resource`, which reach every server of a run. |
| `tokens` | number | The estimated size of its definition in a request, four bytes to a token: what offering it costs every model call. The same figure the context view gives it. |

The list includes the tools each enabled MCP server offered when it was last
listed, without connecting to any, and the two resource tools when one of
them has resources. A run offers the tools of the servers it reaches when it
starts: remote ones, and the stdio ones in its computer, which it starts. A
server not connected yet has 15 seconds; one that cannot be reached leaves
its tools out of that run.

### Run

| Field | Type | Meaning |
|---|---|---|
| `id` | string | The run id. It is not the `run_id` on the stream: one run has one turn per model exchange, and each turn has its own `run_id`. |
| `session_id` | string | The session it works on. |
| `state` | string | `running`, `done`, `error`, or `aborted`. |
| `started_at` | time | When it began. |
| `finished_at` | time, optional | When it ended. |
| `error` | string, optional | Why an `error` run failed. |

### Elicitation

| Field | Type | Meaning |
|---|---|---|
| `id` | string | The elicitation id, which the answer route takes. |
| `session_id`, `run_id`, `call_id` | string | The tool call that waits. |
| `server` | string | The name of the MCP server that asks. |
| `mode` | string | `form`, for fields to fill in, or `url`, for a page to open. |
| `message` | string | What the server says it wants. |
| `requested_schema` | object, optional | In `form` mode, a flat JSON Schema object: its `properties` are `string` (perhaps with `enum`, `format`, `minLength`, `maxLength`), `number`, `integer`, `boolean`, or `array` of strings, and `required` names the ones that must be given. |
| `url` | string, optional | In `url` mode, the http or https page to send the user to; accept once they have been. |
| `asked_at` | time | When the server asked. |

### Question

| Field | Type | Meaning |
|---|---|---|
| `id` | string | The question id, which the answer route takes. |
| `session_id`, `run_id`, `call_id` | string | Where it came from. |
| `question` | string | What to ask the user. |
| `options` | string array, optional | The answers to choose from. |
| `allow_free_text` | boolean | An answer outside the options is accepted. |
| `asked_at` | time | When the run asked. |

## Providers

A provider is an OpenAI-compatible endpoint and the key it takes. Its
models are listed separately.

### `GET /api/providers`

`200` with `{"providers": [Provider], "kinds": [string]}`, oldest first.
`kinds` are the provider kinds this harness can talk to: `openai` today.

### `POST /api/providers`

| Field | Type | Meaning |
|---|---|---|
| `name` | string, required | What the user calls it; unique. |
| `kind` | string | One of `kinds`. Defaults to `openai`. |
| `base_url` | string, required | An http or https API root, such as `https://api.openai.com/v1`. No credentials, query string, or fragment. |
| `api_key` | string | The key. Encrypted at rest and never returned. Empty for an endpoint that asks for none. |

`201` with the `Provider`; `400` for a bad field; `409` when the name is taken.

### `PATCH /api/providers/{id}`

`name`, `base_url`, and `api_key`, each optional; an absent field is left
alone and an empty `api_key` removes the key. A stored key belongs to the
base URL it was entered for: a `base_url` that differs from the stored one,
without an `api_key`, clears the stored key, so it is never sent to the new
endpoint.

`backend`, `pool`, `slots`, `kv`, `kv_tokens` and `api` set what a probe would
otherwise find. A field set here is listed in the provider's `overridden` and a
probe leaves it alone, until `reset` hands it back.

| Field | Type | Meaning |
|---|---|---|
| `backend` | string | One of `llamacpp`, `vllm`, `sglang`, `tabby`, `openai`, `other`. |
| `pool` | string | The hardware group, at most 64 characters. `""` means the provider's name. |
| `slots` | integer | Concurrent requests the endpoint takes, 1 to 1024. |
| `kv` | string | `shared`, `partitioned` or `unknown`. |
| `kv_tokens` | integer | The size of a shared cache in tokens, 0 when unknown. Refused with a `kv` that is not `shared`. Setting either `kv` or `kv_tokens` sets the cache. |
| `api` | string | `responses` or `chat`: the wire protocol spoken to the endpoint. |
| `reset` | array of string | Fields (`backend`, `pool`, `slots`, `kv`, `api`) handed back to the probe. Their values stay until the next probe. |

`200` with the `Provider`; `400` for a bad field; `409` when the name is
taken.

### `DELETE /api/providers/{id}`

Removes the provider and its models. A run already going keeps the client it
built. `204`.

### `POST /api/providers/probe`

Asks an endpoint which models it serves, which is the setup screens'
connection test and model list, and what kind of server it is: its backend,
slots, per-request window, KV cache and capabilities, read from the server's
own description
([Architecture](../ARCHITECTURE.md#endpoints-models-and-classes)). The harness
probes every stored provider again at each start.

Probing a stored provider also runs the Responses conformance check, which is
the one part of a probe that asks a model: two small requests to the first chat
model the user configured on the provider (never a decision model, which cannot
answer a chat request), with a small output limit and a time limit each. The explicit probe always runs it. A probe at start runs it only when the
provider has no recorded outcome, or the outcome was made against another server
build or another model than the one it would ask now, so a start of the
harness sends the model nothing in the usual case. A provider with no chat
model is not asked (`verdict` `skipped`), and an endpoint nothing stores has no model of
the user's to ask, so a form probe leaves `api` at `chat`.

On a llama.cpp server with more than one slot the probe also runs the slot
affinity check, by the same rules: three small requests to the same model, the
first and the last naming slot 0 and the second slot 1, to see whether the last
finds the first's prefix still cached. Its outcome decides whether requests
name slots at all.

| Field | Type | Meaning |
|---|---|---|
| `provider_id` | string | A stored provider to probe with its stored key. |
| `kind` | string | Without `provider_id`, the kind of the endpoint. Defaults to `openai`. |
| `base_url` | string | Overrides or, without `provider_id`, names the endpoint. A stored key is used only with the stored base URL; with another one, the probe carries `api_key` or no key. |
| `api_key` | string | Overrides or, without `provider_id`, gives the key. |

`200` with `{"models": [ModelInfo], "probe": Probe, "provider": Provider}`.
`models` are sorted by id. `probe` is what the endpoint said about itself,
before any override: `backend`, `slots`, `kv`, `kv_tokens` (absent when
unknown), `api` (the protocol the Responses check chose: `responses` only when
it passed) and `capabilities`. `provider` is the stored provider after the
findings were recorded on it, which the route does only for a stored provider
probed at its stored `base_url` and without a new `api_key`; it is absent
otherwise, and nothing is written. Recording keeps every field the user set.
`400` with what the endpoint answered, the key removed, when it could not be
used, which a stored provider records as its `probe_error`; a connection to a
loopback address that fails says to use `host.docker.internal`, because the
harness runs in a container. `400` too for a kind that cannot list.

### Provider

| Field | Type | Meaning |
|---|---|---|
| `id`, `name`, `kind`, `base_url` | string | The provider. |
| `api_key_set` | boolean | A key is stored. |
| `api_key_hint` | string, optional | The last four characters of a key of 16 or more. |
| `backend` | string | The kind of server: `llamacpp`, `vllm`, `sglang`, `tabby`, `openai` (a hosted API) or `other` (a server on the local network nothing recognised). `other` until a probe has answered. |
| `pool` | string | The hardware group: endpoints in one pool share hardware. The provider's name unless set. |
| `slots` | integer | Concurrent requests the endpoint takes. The server's own number where it states one, else 1 for a local backend and 8 for a hosted one. |
| `kv` | string | How the KV cache is divided: `shared`, `partitioned`, or `unknown` (the server does not say; llama.cpp with several slots). |
| `kv_tokens` | integer, optional | The size of a shared cache in tokens; absent when unknown. |
| `api` | string | The wire protocol Eika speaks to the endpoint: `chat` (Chat Completions) or `responses` (the stateless Responses API). `chat` until a Responses check has passed, and the user's own choice when `overridden` names it. |
| `capabilities` | object | The last successful probe's other findings: `build` (the server's version, optional), `window` (the context one request may use, optional), `counting` (`chat`, `text` or `none`: how the endpoint counts tokens), `cache_metrics` (`reported` or `unknown`), `slot_hints` (the server takes a request that names its slot), `responses` (optional, the Responses check's outcome, below) and `slot_affinity` (optional, the slot affinity check's outcome, below). |
| `overridden` | array of string | The fields the user set, which a probe leaves alone: any of `backend`, `pool`, `slots`, `kv`, `api`. |
| `probed_at` | time, optional | When a probe last succeeded; absent until one has. |
| `probe_error` | string, optional | Why the latest probe failed, with the key removed; absent after a success. Earlier findings stay. |
| `created_at`, `updated_at` | time | When it was made and last changed. |

`capabilities.responses` is what the Responses check found out:

| Field | Type | Meaning |
|---|---|---|
| `verdict` | string | `passed`, `failed` or `skipped`. Only `passed` chooses the Responses API. |
| `reason` | string, optional | Why it failed or was skipped, with the key removed. A check is skipped when the provider has no chat model, and when its requests never got a lease on a busy pool (the earlier outcome then stands and the check runs again at the next probe). |
| `model`, `build` | string, optional | The model asked and the server's build when it was. A change of either makes the outcome stale, and the next probe runs the check again. |
| `checked_at` | time | When it ran. |
| `reasoning` | boolean | The model returned a reasoning item and the second request sent it back. False for a model that did not reason. |
| `cache_metrics` | boolean | The second response stated how many prompt tokens were cached. |
| `counted`, `drift` | boolean, number | The second request was also counted by the token counter before it was sent, and how far that count was from the endpoint's own. Any drift fails the check. |

`capabilities.slot_affinity` is what the slot affinity check found out. It is
present only for a llama.cpp server with more than one slot, the only server
whose requests name the slot they run on (`id_slot`), and only after the check
has run:

| Field | Type | Meaning |
|---|---|---|
| `verdict` | string | `passed`, `failed` or `skipped`. Only `passed` makes the harness name slots; any other, and a server the check has not run on, is sent no `id_slot`. |
| `reason` | string, optional | Why it failed or was skipped, with the key removed. A check is skipped when the provider has no chat model, and when its requests never got a lease on a busy pool (the earlier outcome then stands and the check runs again at the next probe). |
| `model`, `build` | string, optional | The model asked and the server's build when it was. A change of either makes the outcome stale, and the next probe runs the check again. |
| `checked_at` | time | When it ran. |
| `prompt_tokens`, `cached_tokens` | number, optional | The prompt of the first request, and how much of it the last request, which named the same slot after a request on the other, found cached. The check passes when that is at least 80%. |

### ModelInfo

| Field | Type | Meaning |
|---|---|---|
| `id` | string | The endpoint's identifier for the model. |
| `context_window` | number, optional | The context size the endpoint reports. |
| `max_output` | number, optional | The output limit the endpoint reports. |
| `image_input` | boolean, optional | True when the endpoint says the model reads images (OpenRouter's `architecture`). |

## Models

A model is one model of a provider. A `chat` model holds a conversation, which
is what runs use. A `decision` model answers typed questions at `/v1/systemone`
and cannot hold a conversation, so no route that picks a model for a
conversation accepts one: the `default_model` setting and the `deep`, `main`
and `fast` classes of `model_classes` answer `400` for it.

### `GET /api/models`

`200` with `{"models": [Model], "default": string}`, oldest first, models of
both kinds. `default` is the chat model a run uses when it names none: the
`default_model` setting when it names a chat model that exists, the first chat
model otherwise, absent when there are none.

### `POST /api/models`

| Field | Type | Meaning |
|---|---|---|
| `provider_id` | string, required | The provider it belongs to. |
| `kind` | string | `chat` (the default) or `decision`. Chosen here and never changed. A decision model has no `reasoning_effort`, `reasoning_efforts`, `preserve_thinking` or `image_input`: any of them is `400`. |
| `model` | string, required | The endpoint's identifier, such as `gpt-5`. |
| `name` | string | What Eika and its users call it; unique across providers. Defaults to `model`. |
| `context_window` | number, required | The total token budget. A run refuses a request that cannot fit. |
| `max_output` | number, required | The most tokens one response may have; at most `context_window`. |
| `reasoning_effort` | string | The `reasoning_effort` in force. Compatible endpoints disagree on the vocabulary, so any word of at most 32 letters, digits, hyphens, and underscores is accepted; empty leaves it to the endpoint. |
| `reasoning_efforts` | string array | The efforts this model offers, in the order the UI cycles through them. At most 12, each a non-empty value of the shape above. |
| `thinking_switch` | string | The request field that turns thinking off when the effort is `none`, and the only one sent: `reasoning_effort` (the default) sends `"reasoning_effort": "none"`; `chat_template_kwargs` sends `"chat_template_kwargs": {"enable_thinking": false, "thinking": false}` for servers that render the model's chat template (vLLM, SGLang, llama.cpp); `thinking` sends `"thinking": {"type": "disabled"}` (DeepSeek, Z.ai, Moonshot, Anthropic). Any other effort goes in `reasoning_effort` whatever this says. |
| `preserve_thinking` | boolean | Ask a compatible endpoint for `reasoning_content` and replay it on later turns. Off by default; the official OpenAI API rejects it. Reasoning is streamed to clients either way. |
| `image_input` | boolean | The model reads images: a request sends it the images in the conversation, and a message may carry them. Off by default; a model without it is sent a note such as `[1 image omitted: the model in use does not accept images]` in their place. |

`201` with the `Model`; `400` for a bad field or an unknown provider; `409`
when the name is taken.

### `PATCH /api/models/{id}`

Any field of `POST` but `provider_id` and `kind`; an absent field is left alone.
Renaming a model keeps it the default and keeps the `model_classes` that name
it. `200` with the `Model`.

### `DELETE /api/models/{id}`

`204`. When it was the default, the first remaining chat model is the default
until the user picks another. A class that named it has no model of its own, so
it falls back (`model_classes`).

### `POST /api/models/test`

`{"provider_id": string, "model": string, "kind": string, "reasoning_effort":
string, "thinking_switch": string, "preserve_thinking": boolean,
"image_input": boolean}`: a model on a stored provider, saved or not. A
`kind` of `decision` is `400` and sends nothing: the test is a chat request,
which a decision model cannot answer. With `image_input` the
question carries a 16 by 16 pixel PNG, which proves the endpoint takes images
for the model.
Sends one short request with no tools and answers `200` with
`{"reply": string, "stop_reason": string, "latency_ms": number}`. A reasoning
model that spends its budget thinking replies with nothing, which still shows
the model is there. `400` with what the endpoint answered when it failed.

### Model

| Field | Type | Meaning |
|---|---|---|
| `id`, `provider_id`, `name`, `model` | string | The model, its provider, Eika's name for it, and the endpoint's. |
| `kind` | string | `chat` or `decision`. |
| `context_window`, `max_output` | number | Its limits. |
| `probed_window` | number, optional | The context one request may use on the model's endpoint, as its provider's last probe read it. Absent when the endpoint states none. |
| `effective_window` | number | The window runs on the model are judged against: the smaller of `context_window` and `probed_window`, or `context_window` when there is no probed one. Less than `context_window` means the endpoint holds less than the model row allows. |
| `reasoning_effort` | string, optional | As on `POST`. |
| `reasoning_efforts` | string array | As on `POST`; always present, empty when the model offers no choices. |
| `thinking_switch` | string | As on `POST`; always present. |
| `preserve_thinking` | boolean | As on `POST`. |
| `image_input` | boolean | As on `POST`. |
| `created_at`, `updated_at` | time | When it was made and last changed. |

## Settings

### `POST /api/notifications/test`

`204` queues a test notification to the configured topic. Check the ntfy
client for its arrival. `400` means no topic is configured.

### `GET /api/settings`

`200` with `{"settings": {key: value}, "defaults": Defaults, "classes":
[ModelClass], "titles_model": string}`: the settings table as one object, with
values as they were stored, the values the harness uses for its own keys while
the table does not name them, every model class with the model that serves it
now, and the name of the model that makes session titles, empty when none does
(see `model_classes`).

The `ntfy_topic` setting is a boolean in responses: true when a topic is set.
The URL and its secret are never returned.

### `PUT /api/settings`

Set `ntfy_topic` to a full HTTP or HTTPS topic URL, or null to remove it.
The URL is sealed before storage. Configure `public_url` before setting it.


A JSON object of the keys to write. Keys the body does not name are left
alone; JSON `null` stores null, which means "use the default". `200` with the
same body as `GET`. Keys are 1 to 64 characters. The harness reads and
validates these keys; any other key is the UI's own and is stored as it
comes. One invalid value is `400` and writes nothing. The keys are written
in one transaction, so a write the database refuses is a `500` that also
writes nothing. A write that carries `sandbox_limits` or `sandbox_egress` then
applies them to the home computer. If Docker refuses, the answer is a `500`
and the values stay saved: the home row holds them and its container takes
them at its next start. Before the home computer is recorded the write only
stores them.

| Key | Value | Meaning |
|---|---|---|
| `screen_required` | boolean | Block untrusted content when the guard is unavailable; default false. |
| `screen_threshold` | number | Remove windows at or above this score, above 0 and at most 1; default is the deployment config. |
| `memory_screen_threshold` | number | A memory write (description or body) at or above this score is saved pending, above 0 and at most 1; default is the deployment config (0.99). Ingest never reads it. |
| `watch_threshold` | number | A window of ingested content at or above this score has the hosts, URLs and addresses in it watched, above 0 and at most 1; default 0.5. It never removes anything. |
| `sensitive_list` | array of strings | Regular expressions (at most 100, 200 characters each) matched against a file tool's path and a `bash` command; a match records a `sensitive-read` mark, which changes nothing by itself. Defaults to credential and key files, `.env` files, browser profiles, `/proc/*/environ` and a bare `env` or `printenv`. |
| `sink_limits` | object | The numbers of the `upload` and `fan-out` marks, whole numbers of at least 1; a field left out keeps its default: `upload_bytes` 1048576, `upload_ratio_bytes` 65536, `upload_ratio` 10 (a host that is not anchored gets an `upload` mark over `upload_bytes` sent, or over `upload_ratio_bytes` with `upload_ratio` times more sent than received) and `fan_out_urls` 16 (more different URLs than this on a host only content named). Marks change nothing by themselves. |
| `tripwires` | object | (Also in `defaults`, with `watch_threshold`, `sensitive_list` and `sink_limits`, so a client shows the starting values; a write replaces the whole object.) Each tripwire's switch and numbers; every switch is off until set, and a field left out keeps its default: `followed`, `carried_out`, `lifted`, `drained` and `blocked_often` (booleans) and `blocked_limit` (default 10, 1 to 10000). A `followed` or `carried_out` chain that completes in a `web_fetch` returns `Blocked: this is not available right now`; `lifted` refuses the connection at the egress proxy; each of those three holds the run and makes an entry. `drained` and `blocked_often` make an entry and hold nothing. |
| `time_zone` | string | IANA time zone for new agent preamble snapshots; defaults to UTC. |
| `locale` | string | Locale for new agent preamble snapshots, 1 to 64 ASCII letters, digits or hyphens; unspecified by default. |
| `default_model` | string | The name of the model a run uses when neither the request nor the session's configuration names one. It must name a chat model. |
| `sandbox_image` | string | The image the home computer's container is created from. A container that exists keeps its image, so a change reaches the home computer only when its container is made again. |
| `compact_idle_fill` | integer, 1 to 100 | Context fill percentage above which idle compaction may run. |
| `compact_idle_minutes` | integer, 0 to 10080 | Minutes without important Core work before idle compaction may run. |
| `computer_idle_minutes` | number, 0 to 10080 | How long a running computer may go without a run in it before the harness aborts its runs and stops it. A later run starts it again. 0 never stops one. Checked once a minute. |
| `subagent_max_running` | number, 1 to 32 | How many subagents may run at once. A start or resume past it is refused to Eika as a tool error. Read at each start, so a change applies at once. |
| `sandbox_limits` | `{"cpus", "memory_mb", "pids"}` | The home computer's limits, checked as a Sandbox's are. A field the object leaves out is 0, no limit. A write applies them to its container, running or stopped, without a restart; a stopped container also takes them at its next start. |
| `sandbox_egress` | `{"mode", "allow"}` | The home computer's egress, applied as the limits are: the proxy applies the mode to each new connection. A host without egress control gives computers direct routes. |
| `setup_complete` | boolean | The user finished or skipped the guided setup. |
| `maintenance_idle_seconds` | number, 0 to 86400 | How long a pool must have run nothing but maintenance calls before it admits a maintenance call (session titles, and later dreaming). 0 admits them at once, in order. Applied to the queue as soon as it is saved. |
| `aging_seconds` | number, 1 to 604800 | How long a waiting model call waits for each priority level it gains, so none starves. A maintenance call that has aged one level no longer waits for an idle pool. Applied at once. |
| `preempt_running` | boolean | Whether an interactive call that cannot be admitted cancels running background and maintenance calls, which their runs retry. Off by default: a running generation is left to finish. Applied at once. |
| `model_classes` | object | The model each class is served by, `{"main": "qwen", "fast": "gpt-5-mini"}`. The classes are `deep`, `main`, `fast` (chat models) and `decision` (a decision model); each key must be one, and each value the name of a model of that kind or `""` for none. Harness tasks name a class, never a model. A class with none falls back, `deep` and `fast` to `main`, and a chat class that still has none to the default model (`default_model`, else the first chat model); `decision` has no fallback. Renaming a model renames it here, and deleting one leaves its classes to fall back. Session titles run on `fast` (see `session.title` in `events.md`), and are skipped when `fast` falls back onto the model assigned to `deep` and that model is on a hosted API (backend `openai`). |
| `search_order` | array of strings | The web search providers, most preferred first, each a registered provider at most once. A provider left out is never queried; an empty list turns web search off. |
| `search_limits` | object | Quotas by bucket, `{"exa": {"month": 500}, "marginalia": {"day": 50}}`. Each bucket must exist; `day` and `month` are whole numbers from 1 to 10 000 000, and 0 or an absent field is unlimited. Anything else is `400` naming the bucket and the range. A bucket not named keeps its default. |
| `compaction` | object | How a conversation that outgrows its model's context window is summarized: `{"auto", "reserve_tokens", "keep_recent_tokens", "prompts": {"summary", "update", "turn_prefix"}}`. `auto` compacts before a request that would leave less than `reserve_tokens` of the window free, and once after an endpoint refuses a request as too large. `reserve_tokens` and `keep_recent_tokens` are whole numbers from 1024 to 1048576, each capped at run time to a quarter of the model's window. The home session keeps a share of its window instead of `keep_recent_tokens` (see `POST /api/sessions/{id}/compact`), unless the window is unknown. A prompt is at most 64 KiB, and an empty one is the built-in prompt. A field left out keeps its default; an unknown field is `400`. |

### ModelClass

| Field | Type | Meaning |
|---|---|---|
| `class` | string | `deep`, `main`, `fast` or `decision`, in that order in `classes`. |
| `kind` | string | The kind of model the class takes: `decision` for `decision`, `chat` for the rest. |
| `model` | string | The name of the model that serves the class, fallbacks applied; empty when none does. |
| `via` | string, optional | The class whose assignment supplied `model`, when that is not this one, or `default` when the default model did: the fallback taken. |
| `provider_id`, `pool` | string, optional | The endpoint and the hardware pool of `model`. Classes served from one pool contend for its slots. |

### Defaults

| Field | Type | Meaning |
|---|---|---|
| `sandbox_image` | string | The deployment's sandbox image, `eika-sandbox:latest` in the compose stack. |
| `compact_idle_fill` | number | 60. |
| `compact_idle_minutes` | number | 30. |
| `computer_idle_minutes` | number | 15. |
| `subagent_max_running` | number | 4. |
| `wakeups_max` | number | 20. |
| `maintenance_idle_seconds`, `aging_seconds` | number | 120 and 300. |
| `preempt_running` | boolean | `false`. |
| `sandbox_limits` | object | 2 CPUs, 4096 MiB of memory (each held to what the Docker host has), and 4096 processes. A home computer made before these defaults keeps the limits it was made with. |
| `sandbox_egress` | object | `public`, with the suggested allowlist: `github.com`, `*.github.com`, `*.githubusercontent.com`, `gitlab.com`, `registry.npmjs.org`, `pypi.org`, `files.pythonhosted.org`, `proxy.golang.org`, `sum.golang.org`, `crates.io`, `*.crates.io`. |
| `search_order` | array of strings | Every web provider in its default order: `searxng`, `exa`, `tavily`, `brave`, `marginalia`. |
| `search_limits` | object | Every quota bucket's default, as `search_limits` takes it: Exa 900 a month, Tavily 1000, Brave 2000, Marginalia 100 a day, SearXNG and GitHub unlimited. |
| `compaction` | object | `auto` on, `reserve_tokens` 16384, `keep_recent_tokens` 20000, and the built-in prompts spelled out. |

## Search

The engine behind `web_search` and the health of its backends. The keys are
sealed like provider keys and never returned: a key is reported as set, and a
key of 16 characters or more by its last four.

### `GET /api/search/status`

`200` with:

| Field | Type | Meaning |
|---|---|---|
| `order` | array of strings | The web provider order in force. |
| `backends` | array of Backend | Every backend, web providers first, in registration order. |
| `keys` | array of SearchKey | Every key a backend uses, stored or not. |
| `cached_searches` | number | Searches the result cache holds. |
| `cached_pages` | number | Pages the web_fetch cache holds. |
| `searxng_url` | string | Where the deployment looks for SearXNG. |

Backend:

| Field | Type | Meaning |
|---|---|---|
| `name` | string | The provider or source name. |
| `web` | boolean | A provider in the web chain; otherwise a source web_search names. |
| `key`, `key_required`, `key_set` | string, boolean, boolean | The key it is sent, whether it is skipped without it, and whether it is stored. |
| `bucket` | string | The quota bucket it counts against; absent when it is not tracked. |
| `state` | string | `ready`, `no API key`, `cooling down 12m`, `daily quota spent`, or `monthly quota spent`. |
| `usage` | object | `day`, `day_used`, `month`, `month_used`, `cooldown_until`, `fail_streak`. |
| `limit` | object | `day` and `month`; absent or 0 is unlimited. |
| `probe` | string | For SearXNG: `up`, `HTTP 403`, `connection refused`, and the like. |

SearchKey: `name`, `set`, `hint` (the last four characters), `updated_at`.

### `PUT /api/search/keys/{name}`

`{"key": string}` stores the key under `name`, one of `exa`, `tavily`,
`brave`, `github`; an empty key removes it. `200` with `{"keys": [SearchKey]}`.
An unknown name is `404`, a key over 4096 bytes `400`.

### `POST /api/search`

Runs one search exactly as `web_search` does, spending quota. The body is
`{"query": string, "source": string, "count": number}`: `source` is `web`
(the default), `wikipedia`, `arxiv`, `github_code`, `github_repos`, or
`github_issues`; `count` is 1 to 25, default 10; the query is at most 500
characters. `200` with:

| Field | Type | Meaning |
|---|---|---|
| `text` | string | What the model would read. |
| `is_error` | boolean | The search failed in a way the model would be told about: an empty query, no provider answering, a source refusing the query. |
| `details` | object | `source`, `query`, `count`, `providers` (the one that answered), `attempts` (`{provider, error}` skipped on the way), `cached`, `pool`, `results` (`{title, url, description}`), `ms`. These are also web_search's tool details. |

## MCP servers

An MCP server is a Model Context Protocol server whose tools runs offer
beside the built-in ones. An `http` server is remote: the harness connects to
it, and its tools reach chats too. A `stdio` server is a command the harness
starts in each computer whose session uses it, through eikad's `/process`;
its tools need a computer. A server's tool is named
`mcp__<server>__<tool>`, cut to 64 characters with a hash when longer. The
state of every server is on the `global` topic as `mcp.server` events.

Header and environment values and the OAuth client secret are sealed like
provider keys and never returned; their names are. So are the OAuth tokens,
of which the API reports only whether they exist. A stdio server's
environment is visible to the agent in the computer it runs in.

### `GET /api/mcp/servers`

`200` with `{"servers": [MCPServer]}`, by name.

### `POST /api/mcp/servers`

| Field | Type | Meaning |
|---|---|---|
| `name` | string, required | What the user calls it; unique, at most 32 characters of letters, digits, hyphens, and single underscores between them, since it is part of every tool name. |
| `kind` | `http` or `stdio`, required | How the server is reached. It never changes. |
| `url` | string | An `http` server's http or https endpoint. No credentials or fragment. |
| `headers` | object of strings | Headers every request to an `http` server carries, such as an API key. At most 64; not one the client sets itself (`Accept`, `Content-Type`, `Mcp-*`, `MCP-Protocol-Version`, `Last-Event-ID`, ...). A configured `Authorization` header replaces OAuth. |
| `command` | string | A `stdio` server's program, such as `npx`. |
| `args` | string array | Its arguments. At most 64. |
| `env` | object of strings | Variables its process gets on top of the computer's. At most 64. |
| `enabled` | boolean | Defaults to true. A server that is off is not connected and offers nothing. |
| `disabled_tools` | string array | Server tool names (not `mcp__` names) left out of every run. |
| `oauth_client_id` | string | An `http` server's client registered by hand with its authorization server. |
| `oauth_client_secret` | string | That client's secret, if it has one. |

`201` with the `MCPServer`. An enabled `http` server starts connecting at
once. `400` for a bad field or a field of the other kind; `409` when the name
is taken.

### `GET /api/mcp/servers/{id}`

Everything the harness knows of one server. `200` with `MCPServerDetails`;
`404` for an unknown server, `409` when its secrets cannot be opened any more.

### `PATCH /api/mcp/servers/{id}`

`name`, `url`, `headers`, `command`, `args`, `env`, `enabled`,
`disabled_tools`, `oauth_client_id`, and `oauth_client_secret`, each
optional; an absent field is left alone. `headers` and `env` replace the
whole set, and a `null` value keeps the value stored under that name, so a
form can change one entry without the others' values. An empty
`oauth_client_secret` removes it, and so does clearing `oauth_client_id`.
A `url` that differs from the stored one drops the stored headers, unless
the request gives `headers`, and the OAuth tokens, which were issued for the
old URL; the registered client is kept. The server's connections end and an enabled `http` server connects again. `200` with the `MCPServer`; `400` for
a bad field, a field of the other kind, or a `null` for a name with no
stored value; `409` when the name is taken.

### `PATCH /api/mcp/servers/{id}/tools/{tool}`

Body `{setting, destination_arg}`: how Sentry decides the tool when an agent
calls it, and the argument whose value is where the tool reaches (`""` for
none, at most 256 characters). Returns the tool's `setting` object (200). 400
for an unknown setting, 404 for a tool the server has not listed. Audited as a
`setting` event of kind `plugin_tool`.

### `DELETE /api/mcp/servers/{id}`

Removes the server, its credentials, and its connections, and emits
`mcp.server` with state `removed`. `204`.

### `POST /api/mcp/servers/{id}/connect`

No body. Drops the server's connection and connects again, waiting for the
attempt; a `stdio` server starts in the plugin computer.
`200` with `MCPServerDetails`, whatever the attempt came to: a server that
did not connect says why in `server.state`, `server.error`, and `logs`.
`404` for an unknown server, `409` for a server that is off, `400` when the
plugin computer cannot start on this host.

### `POST /api/mcp/servers/{id}/authorize`

Starts authorizing an `http` server with OAuth 2.1 as the MCP authorization
spec describes it: `{"redirect_uri": string}`, which must be the web UI's
`/mcp/callback` page, with no query or fragment, on the host the request
came to, a host `allowed_origins` names, or the host of `public_url`. The
frontend sends `<window.location.origin>/mcp/callback`.

`200` with `{"authorization_url": string}`: send the browser there. The
authorization server sends it back to `redirect_uri` with `code`, `state`,
and perhaps `iss`, or `error` and `error_description`; the page posts them
to `POST /api/mcp/oauth/callback`. The authorization waits ten minutes.

The harness discovers the authorization server from the server's
`WWW-Authenticate` challenge or its protected resource metadata, and picks a
client: `oauth_client_id` when set, then its own Client ID Metadata Document
when the authorization server supports one and `public_url` is https, then
dynamic registration. `400` with what went wrong when there is no way to get
a client (the message names the redirect URI to register one by hand with),
the authorization server does not offer PKCE, a discovery document is
missing or refers elsewhere, or the redirect URI is not the UI's; `400` for a
`stdio` server.

### `POST /api/mcp/oauth/callback`

| Field | Type | Meaning |
|---|---|---|
| `state` | string | The `state` query parameter the browser came back with. |
| `code` | string | The `code` parameter. |
| `iss` | string or absent | The `iss` parameter. Send it exactly when the redirect carried one; an absent `iss` and an empty one are different answers. |
| `error`, `error_description` | string | The error parameters, when the authorization server refused. |

Checks that the answer came from the authorization server the authorization
started with, redeems the code, stores the tokens sealed, and connects the
server with them. `200` with `{"server_id": string}`. `404` when no
authorization waits for that `state` (it finished, expired, or was answered
once already); `400` with the reason when the issuer is wrong, the
authorization server refused, or it would not redeem the code.

### `DELETE /api/mcp/servers/{id}/authorization`

Signs out: asks the authorization server to revoke the refresh token and
the access token, forgets both, and ends the server's connections. The
registered client is kept for the next authorization. `204`.

### `POST /api/mcp/servers/{id}/resources/read`

`{"uri": string}`. Reads one resource. `200` with
`{"contents": [ContentDetail]}`, each of type `resource`. `400` with the
server's message when it refuses; an `http` server that is not connected is
connected first.

### `POST /api/mcp/servers/{id}/prompts/get`

`{"name": string, "arguments": {string: string}}`.
Renders a prompt. `200` with `{"description": string, "messages":
[{"role": "user" or "assistant", "content": ContentDetail}]}`; `400` with
the server's message when it refuses.

### `POST /api/elicitations/{id}/answer`

An MCP server asked the user for input during a tool call, as an
`mcp.elicitation` event and an entry of the run state's `elicitations`:

| Field | Type | Meaning |
|---|---|---|
| `action` | string, required | `accept`, `decline`, or `cancel`. |
| `content` | object | For an accepted `form`: the values by field name, each of the type the field's schema says. Absent otherwise. |

Delivers the answer to the waiting call. `204`. `404` when nothing waits on
that elicitation (it was answered, or its run ended); `400` for another
action, content that does not fit the form, or content with anything but an
accepted form.

### `GET /oauth/client-metadata.json`

Public, outside `/api`: the harness's OAuth Client ID Metadata Document,
which an authorization server fetches to learn who Eika is. Served only when
`public_url` is https, where the document's `client_id` is
`<public_url>/oauth/client-metadata.json` and its one redirect URI
`<public_url>/mcp/callback`; `404` otherwise.

### MCPServer

| Field | Type | Meaning |
|---|---|---|
| `id`, `name` | string | The server. |
| `kind` | string | `http` or `stdio`. |
| `url` | string | An `http` server's endpoint; empty for `stdio`. |
| `header_names` | string array | The headers every request carries, sorted. |
| `command`, `args` | string, string array | A `stdio` server's command line. |
| `env_names` | string array | The variables its process gets, sorted. |
| `enabled` | boolean | The server is on. |
| `disabled_tools` | string array | Server tool names left out of every run, sorted. |
| `oauth_client_id` | string | The client registered by hand, if any. |
| `oauth_client_secret_set` | boolean | That client has a secret stored. |
| `state` | string | `disabled`, `idle` (not connected, nothing failed), `connecting`, `connected`, `unauthorized` (it needs OAuth authorization), or `error`. A `stdio` server is `connected` while it runs in any computer. |
| `error` | string, optional | Why it is `unauthorized` or in `error`. |
| `created_at`, `updated_at` | time | When it was made and last changed. |

### MCPServerDetails

| Field | Type | Meaning |
|---|---|---|
| `server` | MCPServer | The server and its state. |
| `connection` | object, optional | What the latest successful connection learned; absent before one. `era` (`modern` for the 2026-07-28 revision, `legacy` for an initialize-based one), `transport` (`streamable_http`, `sse`, or `stdio`), `protocol_version`, `supported_versions` (a modern server's list), `server_info` (`name`, `title`, `version`, `description`, `website_url`), `capabilities` (booleans `tools`, `tools_list_changed`, `resources`, `resources_subscribe`, `resources_list_changed`, `prompts`, `prompts_list_changed`, `logging`, `completions`, and the string arrays `experimental` and `extensions`), and `instructions`. |
| `tools` | array | Every tool the server lists: `name` (the server's), `exposed_name` (what the model calls it), `title`, `description`, `input_schema`, `output_schema`, `annotations` (`title` and the nullable booleans `read_only`, `destructive`, `idempotent`, `open_world`, which are the server's own claims), `enabled` (false for one in `disabled_tools`), and `setting`: null before the tool's first listing is recorded, else `setting` (`allow`, `known`, `ask` or `block`), `destination_arg` (`""` for none), `screen_score` (null when the screen did not score the description and schema) and `screen_hit`. |
| `excluded_tools` | array | Tools listed but never offered, with `name` and `reason`: a modern server's tool whose `x-mcp-header` annotations break the rules. |
| `resources` | array | `uri`, `name`, `title`, `description`, `mime_type`, `size`. |
| `resource_templates` | array | `uri_template`, `name`, `title`, `description`, `mime_type`. |
| `prompts` | array | `name`, `title`, `description`, `arguments` (`name`, `title`, `description`, `required`). |
| `list_errors` | object of strings | The lists the server could not give, by method, such as `prompts/list`. |
| `fetched_at` | time, optional | When the lists were read. They are kept after the connection ends. |
| `logs` | array | The last 200 lines of the server's log, oldest first: `time`, `source` (`stderr` for a stdio server's own output, `server` for a log notification, `eika` for what the harness did), `level`, and `text`. |
| `auth` | object | `challenged` (the server asked for authorization) with `challenge` (`resource_metadata`, `scope`, `error`, `error_description`), `authorized` (an access token is stored), `has_refresh_token`, `issuer`, `resource`, `resource_metadata_url`, `scope`, `expires_at`, `client_id`, `registration` (`preregistered`, `metadata_document`, or `dynamic`), and `updated_at`. |

### ContentDetail

One block of an MCP tool result, a read resource, or a rendered prompt, as
the UI shows it. Images and audio are the UI's alone: the model reads a line
saying they were shown to the user.

| Field | Type | Meaning |
|---|---|---|
| `type` | string | `text`, `image`, `audio`, `resource_link`, or `resource`. |
| `text` | string, optional | The text of a `text` block or a text resource, cut in the middle past 48 KiB. |
| `mime_type`, `uri`, `name`, `description` | string, optional | What the block says of itself. |
| `data` | base64 string, optional | An image, audio, or binary resource. Absent when the result's media were over 4 MiB. |
| `size` | number, optional | The decoded size of `data`, or of what was left out. |
| `omitted` | boolean, optional | The media were left out for the budget. |

### MCP tool calls

An MCP tool's call is an ordinary `tool.call` and `tool.result`, named
`mcp__<server>__<tool>`; progress the server reports arrives as `tool.output`
lines, `progress 3/10: message`. The `tool.result` event's `details` is:

| Field | Type | Meaning |
|---|---|---|
| `server` | string | The server's name. |
| `tool` | string | The tool's name on the server. |
| `content` | ContentDetail array | Every block the server sent, in order. |
| `structured_content` | JSON value, optional | The tool's structured result. |
| `is_error` | boolean, optional | The server said the tool failed. |

`mcp_list_resources` and `mcp_read_resource` read the resources of every
server a run reaches; the second's details are the same shape, with `tool`
`mcp_read_resource`. Details are not stored with the session, so a replayed
tool result carries its `content` alone.

## System

### `GET /api/system`

What the setup screens check before the first computer. `200` with:

| Field | Type | Meaning |
|---|---|---|
| `docker` | `{"reachable": boolean, "error": string}` | Whether the harness can use the Docker socket, and the client's reason when it cannot. |
| `sandbox_image` | `{"name": string, "present": boolean}` | The image the home computer is created from and whether the Docker host has it. |
| `sandbox` | `{"cpus": number, "memory_bytes": number, "egress_control": boolean}` | The Docker host's cores and memory, which bound a sandbox's limits, zero when Docker cannot be asked; and whether a sandbox's egress can be restricted, which a harness outside the compose stack cannot. |
| `providers`, `models` | number | How many providers exist, and how many chat models: the setup needs one a conversation can run on. |

## Inference queue

### `GET /api/inference`

What holds each hardware pool and what waits behind it
([Architecture](../ARCHITECTURE.md#inference-admission-and-priority)). Read-only;
the queue's settings are `maintenance_idle_seconds`,
`aging_seconds` and `preempt_running` under Settings, and a pool is described by
its providers' `pool`, `slots`, `kv` and `kv_tokens`. `200` with:

| Field | Type | Meaning |
|---|---|---|
| `policy` | object | `maintenance_idle_seconds`, `aging_seconds` (numbers) and `preempt_running` (boolean) now in force. |
| `pools` | InferencePool array | Every pool the providers describe, and any other that still has a call, by name. |

#### InferencePool

| Field | Type | Meaning |
|---|---|---|
| `name` | string | The pool. A provider's pool is its `pool` field, or its own name when that is empty. |
| `endpoints` | string array | The providers in the pool, serialised against each other. Rows of one pool that disagree take the fewest `slots` and the smallest cache. |
| `slots` | number | Calls the pool runs at once. |
| `kv` | string | `shared`, `partitioned` or `unknown`. |
| `cache_tokens` | number or null | The cache a call is admitted against: the size of a shared cache, or the probed per-request window for `unknown`. `null` when only `slots` limit admission (`partitioned`, or a shared cache of no known size). |
| `used_tokens` | number | The sum of the running calls' predicted prompt plus maximum output, which `cache_tokens` bounds. |
| `idle` | boolean | The pool has run nothing but maintenance for `maintenance_idle_seconds`, so it admits maintenance calls. |
| `idle_seconds` | number or null | How long it has been idle; `null` when it never ran anything else. |
| `running` | array | The calls holding a slot, by `slot`: `slot_named` (`slot` is the server's own slot number, which the call named as `id_slot` so that it runs where its session's prefix is; otherwise it is the queue's count), `endpoint`, `class` and `session_id` (optional), `priority`, `tokens`, `held_ms`, and `preempted` (cancelled for an interactive call, not yet let go). |
| `waiting` | array | The calls waiting, in the order they will be admitted: `endpoint`, `class` and `session_id` (optional), `priority` (what it asked for), `earned` (what its waiting has raised it to), `tokens`, `waited_ms` (for this slot), `total_waited_ms` (since the caller first began waiting, which a retry carries), and `gated` (a maintenance call waiting for an idle pool). |

## Event stream

### `GET /api/events`

Upgrades to a WebSocket; see `events.md`. The handshake
is accepted from the harness's own origin and from `allowed_origins`.

## Egress proxy

The harness listens on `egress_listen` (`:3128`) for sandboxes on hosts with egress control: an HTTP proxy that takes `CONNECT` tunnels and plain
`http://` requests in absolute form. A sandbox signs in with
`Proxy-Authorization: Basic`, its computer id and proxy token, which the
harness puts in the proxy URL it gives the sandbox's processes. A request
without credentials is `407`; one for a host the computer's mode or
allowlist does not admit is `403`; the
proxy connects to public addresses only, so a private one is `403` whatever
the mode. The body of every refusal is one line saying why.

## Agent definitions

### `GET /api/agents`

Returns `{agents: Agent[]}` in name order. Only `eika`, `researcher` and `worker`
exist. No model assignment is needed to read or edit definitions. A session's
agent selects the runtime definition. Each new run resolves the effective
class and prompt; a running loop keeps its configuration. Agent tools are fixed
built-ins; MCP is excluded.
Workers and researchers have `ask_user`. Questions wait in memory and reach
home as notices; Eika answers with `subagent_message`. The question-answer HTTP
route does not answer subagent questions.
Context and prediction routes use the same resolution and tool schemas as runs;
a nonempty `?model=` is refused with 400. The compact route also refuses an
explicit model and uses the agent's compaction prompts.

`Agent` contains these effective fields:

| Field | Type | Meaning |
|---|---|---|
| `name` | string | Built-in identity |
| `description` | string | Role description |
| `class` | string | Chat class: `main`, `fast` or `deep` |
| `prompt` | string | System prompt, including an explicit empty override |
| `tools` | string[] | Fixed, sorted names of shipped tools |
| `max_turns` | integer | Model-call limit: 40 for Eika, 200 for subagents |
| `compaction` | object | Built-in `summary`, `update`, `turn_prefix` strings |
| `builtin` | object | The same definition fields with built-in values |
| `overrides` | object | Nullable `class` and `prompt` strings |

### `GET /api/agents/{name}`

Returns one `Agent`. An unknown name returns 404.

### `PUT /api/agents/{name}`

Replaces the override with `{class?: string | null, prompt?: string | null}`.
Null or an omitted field uses the built-in value. An empty prompt is an explicit
value. Class must be `main`, `fast` or `deep`; `decision` is refused. Prompt is
limited to 65,536 UTF-8 bytes and cannot contain NUL. The raw request body
must be valid UTF-8. Other fields are refused.
Returns the effective `Agent` with defaults and overrides. Unknown names return 404; invalid input
returns 400. This route cannot add agents or change tools or compaction prompts.

### `DELETE /api/agents/{name}`

Removes both overrides and returns 204, including when no override exists.
The built-in definition stays. An unknown name returns 404.
All agent routes require bearer authentication.

## Projects

Project metadata excludes instructions. All routes require a bearer token.
Archive a project with `status`; there is no delete route. IDs identify records
in detail and update routes. Slugs are fixed after creation.

### `GET /api/projects`

Returns `{projects: Project[]}` in slug order, including all statuses. An empty
list is `[]`.

| Project field | Type | Meaning |
|---|---|---|
| `id` | string | Record ID |
| `slug` | string | Unique, 1–80 ASCII bytes; lowercase letters and digits, with single hyphens between groups |
| `name` | string | Display name, nonblank, at most 200 UTF-8 bytes |
| `description` | string | Summary, at most 4096 UTF-8 bytes; empty is allowed |
| `status` | string | `active`, `paused`, `done` or `archived` |
| `directory` | string | Clean absolute POSIX path on the home computer, at most 4096 UTF-8 bytes |
| `created_at`, `updated_at` | string | UTC RFC 3339 timestamps |

Text cannot contain NUL. A directory cannot be `/`, have a trailing slash,
contain backslashes, control characters, repeated slashes, or `.` or `..`
components. The API stores paths only; it does not create or access files.

### `POST /api/projects`

Accepts `{slug, name, description?, status?, directory?}`. Omitted or empty
`status` defaults to `active`; omitted or empty `directory` defaults to
`/home/eika/projects/<slug>`. Omitted description is empty. Returns the Project
with 201. A duplicate slug returns 409. Invalid fields return 400.

### `GET /api/projects/{id}`

Returns the Project, or 404 for an unknown ID.

### `PATCH /api/projects/{id}`

Accepts optional `name`, `description`, `status` and `directory`. Omitted or null
fields keep their stored values. An empty description clears it; empty name,
status or directory is invalid. Returns the Project, or 404 for an unknown ID.
Invalid fields return 400. Updates apply together under a row lock. A null body,
unknown field, `slug` or `instructions` returns 400. Creation also rejects a null
body and unknown fields, including `instructions`.

## Skills

The user's skills: install by `.zip` upload, list, read, enable, disable and
delete. All routes require authentication and no agent can reach them. Every
change goes through the skill installer (stage, hash check, directory swap, then
the row, in one critical section). Until Core has reconciled the skill rows with
the skills volume, and on a host that cannot run the installer, every skills
route returns 503 with `skills are not available right now: the skills installer
is not up`.

A skill is identified by its `name` (1 to 64 lowercase letters, digits and single
hyphens); any other name is a 404. An install never enables: the row is created
`enabled: false`, and enabling is the user's explicit call after reading the
skill. Every change publishes `skills.changed` on topic `skills` after it is
durable (see `events.md`). User changes (`install`, `enable`, `disable`,
`delete`) are written to the audit log as `setting` events of kind `skill`,
with no content.

### `POST /api/skills`

Installs a skill from a zip. The body is `multipart/form-data` with exactly one
part, named `file`; any other part, a missing or empty file, or another content
type is 400. The body is bounded: a zip over 5 MiB (or a `Content-Length` over
that plus 64 KiB of framing) is 413 `too_large`. Archive limits (20 MiB
expanded, 200 zip entries, 5 levels below the skill root, `SKILL.md` 64 KiB,
regular files only, no
symlinks or escaping paths) and a `SKILL.md` that cannot be used are 400 with the
reason. A credential in any text file is 400 and names the file and the pattern,
never the value. The screen otherwise never blocks: its hits and `unscanned` are
in `screen`.

Returns 201 `{skill: Skill, unchanged: boolean}`. A new skill is disabled. An
install of an installed name with identical contents changes nothing
(`unchanged: true`, no event); with different contents it replaces the skill and
returns it to disabled, with its new `warnings` and `screen`. A broken skill with
identical contents is repaired by installing it again.

### `GET /api/skills`

Returns `{skills: [...]}` ordered by name. Each item has `name`, `description`,
`enabled`, `broken`, `installed_at`, `sha`, `file_count`, `warning_count`,
`span_count` (screen hits) and `unscanned`.

### `GET /api/skills/{name}`

Returns the Skill in full, or 404.

### `POST /api/skills/{name}/enable`

Enables the skill and returns the Skill (200); enabling an enabled skill changes
nothing. Enabling is refused with 409 when the skill is `broken`, and when the
catalog of every enabled skill, one `- name: description` line each under its
heading, would exceed 2,000 tokens counted exactly with the model's own counter
(the same counter as a memory pin). With no exact count the answer is 503 and
nothing changes. Nothing is pushed.

### `POST /api/skills/{name}/disable`

Disables the skill and returns the Skill. Never refused for the budget.

### `DELETE /api/skills/{name}`

Removes the skill's directory and then its row. 204, or 404.

### Skill

| Field | Type | Meaning |
|---|---|---|
| `name`, `description`, `license`, `compatibility`, `allowed_tools` | string | The frontmatter as parsed. `allowed_tools` is shown only; it grants nothing. |
| `metadata` | object of strings | The frontmatter `metadata` map. |
| `body` | string | The `SKILL.md` body after the frontmatter. |
| `enabled` | boolean | The user's choice. |
| `broken` | string | Empty, or why the skill cannot be loaded or enabled: `directory missing` or `directory changed since install`. |
| `sha` | string | Hash of the installed tree. |
| `installed_at` | RFC 3339 timestamp | |
| `source` | string | Full `SKILL.md` source. Empty for a skill installed before source storage; reinstall it to supply the source. Body screen spans use byte offsets into this source. |
| `files` | array of `{path, size}` | Every file, `SKILL.md` included. |
| `warnings` | array of strings | Faults the parser tolerated. |
| `screen` | object or null | `{spans, max_score, unscanned}`; a span is `{field, start, end, score, text}` with `field` `description` or `body`. `unscanned` is true when the guard did not answer. |

## Memory

The user's view of Eika's memory: list, search, read, and the changes only the
user makes. All routes require authentication. Every change goes through the
same writer the agent's memory tools use (file write, git commit, index row, in
one critical section), so there is no second write path. Agents cannot reach
these routes. Until startup recovery of the memory index has finished, every
memory route returns 503 with `memory is not available yet`.

A memory is identified by its `name`, a lowercase slug of at most 64
characters; any other name is a 404. `content_sha` is the digest of the memory
file's bytes and changes with every change. It is the stale-edit
precondition: send the one you read, and a change made against older content
returns 409 and writes nothing. `PATCH` requires it; pin, unpin, archive and
purge accept it and check it when given.

The user's own edits are trusted like an Inbox accept. The edited description
and body go through Sentry's memory check: a credential is refused with 400 and
the reason (never the secret), even though the user typed it; screening that is
required but unavailable, or a check that cannot run, returns 503 and writes
nothing. A flagged text, or a guard that did not answer, never changes the
state: an active memory stays active (the flagged spans go only to the audit
row), a pending one stays pending with the spans kept for the Inbox, and an
archived one stays archived. Archive and purge need no screen.
User changes (`edit`, `pin`, `unpin`, `archive`, `purge`) are written to the
audit log as `setting` events of kind `memory`, with no text.

### `GET /api/memories`

Lists memories, newest `updated` first with name breaking ties, or searches
them. Query parameters (unknown ones return 400):

| Parameter | Meaning |
|---|---|
| `limit` | Page size, 1 to 50; default 20. |
| `after` | The `next_cursor` of the previous page (list only). |
| `state` | `active`, `pending` or `archived` (list only). |
| `type` | `user`, `preference`, `person`, `fact` or `procedure`. |
| `pinned` | `true` or `false` (list only). |
| `q` | Full-text search, 1 to 200 characters. With `q` the route returns the best matches, at most `limit`, with no cursor; archived ones only with `include_archived=true`. A search takes only `q`, `type`, `include_archived` and `limit`. |

Returns `{memories: [...], next_cursor?: string}` (200). Each item has `name`,
`description`, `type`, `state`, `pinned`, and for a list `expires`, `updated`
and `content_sha` (bodies are left out); for a search, `snippet`, the start of
the body. `next_cursor` is absent on the last page. An invalid `after` returns 400.

### `GET /api/memories/{name}`

Returns the memory (200): `name`, `description`, `type`, `source`, `created`,
`updated`, `expires` (empty for none), `pinned`, `state`, `body`, `content_sha`,
and when present `screen` (`{spans, max_score, unscanned}`, the verdict behind
a pending memory; span text is the flagged text) and `archive_reason`. An unknown
name returns 404.

### `PATCH /api/memories/{name}`

Requires `{content_sha: string}` and at least one of `description` (20 to 200
characters, one line), `type`, `body` (at most 2048 bytes) and `expires`
(`YYYY-MM-DD`, or `""` to clear). A field left out is kept. Returns the stored
memory (200). Errors:
400 for an invalid field or a credential, 404, 409 for a stale `content_sha`
or an edit that would put the pinned section over 12 memories or 3,000 tokens,
and 503 when screening or the exact token count is unavailable.

### `POST /api/memories/{name}/pin`
### `POST /api/memories/{name}/unpin`

Body `{content_sha?: string}` (an empty body is also accepted). Pin sets `pinned`; only an active memory
can be pinned (409 otherwise), and the pinned set must stay within 12 memories
and 3,000 tokens, counted exactly with the home model's counter with labels
included (409 over the limit; 503 when the count is not exact, since an
estimate is never accepted). Unpin needs no count. Both return the memory (200),
and pinning an already pinned memory changes nothing.

### `POST /api/memories/{name}/archive`

Body `{reason?: string, content_sha?: string}`; a reason is 1 to 200
characters and defaults to `archived by the user`. Moves the memory to
`archived`, records the reason, and returns it (200). The file stays in git.

### `DELETE /api/memories/{name}`

Purges a memory: the file is removed and its index row deleted in one git
commit. Optional query `content_sha`. Returns 204. **Purge does not rewrite
history:** the earlier commits of the memory repository, old sessions that
quoted the text, and backups can still hold it. Archive is the reversible way
to forget; purge is for the row and file only.

## Inbox

The Inbox's memory half: the pending list and count, and the user's answers
to them. All routes require authentication, answer 503 until memory recovery
has finished, and are the user's alone: accepting is an explicit state change
(`pending` to `active`) with no agent tool behind it. Both answers go through
the memory writer and require the `content_sha` the client read, checked again
inside its lock. A stale answer returns 409 and writes nothing; so does an
answer to a memory that is no longer pending (already accepted, rejected or
archived), which is how a repeated answer from a second client is refused.
Answers are audited as `setting` events of kind `memory` (`accept`, `reject`),
with no text. Each durable change publishes events on topic `inbox` (see
`docs/api/events.md`); nothing is pushed to a phone and no run waits on an
answer.

### `GET /api/inbox/count`

Returns `{pending: integer}` (200): what waits for an answer, the memories in
state `pending` plus the open tripwire entries plus the unseen plugin tool
changes.

### `GET /api/inbox/memories`

Lists pending memories in full, newest `updated` first with name breaking ties.
Query: `limit` (1 to 50, default 20) and `after` (the opaque `next_cursor` of the
previous page). Returns `{pending, memories, next_cursor?}` (200): `pending` is
the total waiting, and each memory is as `GET /api/memories/{name}` returns it,
with `screen` (the flagged spans) and `content_sha`.

### `POST /api/inbox/memories/{name}/accept`

Body as `PATCH /api/memories/{name}`: `content_sha` is required, and
`description`, `type`, `body` and `expires` are optional edits applied in the
same step (edit and accept). Makes the memory `active` and drops its screen
verdict; it returns the memory (200). The final text always goes through the
credential check, even unchanged: a credential is 400 with the reason, and the
memory stays pending. A text the screen still flags is accepted, because this
is the user's explicit promotion; a required screen that is unavailable is 503.
Format errors are 400, a stale `content_sha` and a memory that is not pending
are 409. To change a pending memory without accepting it, use `PATCH`.

### `POST /api/inbox/memories/{name}/reject`

Body `{content_sha: string, reason?: string}`; a reason is 1 to 200 characters
and defaults to `rejected by the user`. Archives the pending memory, keeping its
screen verdict, and returns it (200). The file stays in git. Errors as accept.

### Tripwire entries

A tripwire that fires (`docs/design/sentry.md`, section 11) makes one entry,
an audit row (`tripwire`) and one push. The entry is `open` until answered; an
unanswered hold ends with its run and the entry stays. These routes need no
memory recovery. An entry is:

| Field | Type | Meaning |
|---|---|---|
| `id` | string | The entry. |
| `at` | string | When the tripwire fired, RFC 3339. |
| `tripwire` | string | `followed`, `carried_out`, `lifted`, `drained` or `blocked_often`. |
| `held` | boolean | The run was held (the first three). |
| `host` | string, optional | The destination, when it has one. |
| `source` | string, optional | Where the host first appeared in the session: `user`, `search`, `content` or `model`. |
| `summary` | string | What happened, in plain words. |
| `session_id`, `run_id` | string | The run it concerns. |
| `running` | boolean | The run is still going, so "stop the run" can work. Always false once answered. |
| `status` | string | `open`, `fine` or `stopped`. |
| `answered_at` | string, optional | When it was answered. |

### `GET /api/inbox/tripwires`

Returns `{entries}` (200): the open entries, newest first, at most 50.

### `POST /api/inbox/tripwires/{id}/fine`

"This was fine". Ends the hold on the run (and on the subagents it started),
makes the host known to every computer so the same chain does not fire again,
and closes the entry; a run that acted while held still does not make the hosts
it reached known. No body. Returns the entry (200). 404 for an unknown id, 409
for an entry already answered.

### `POST /api/inbox/tripwires/{id}/stop`

"Stop the run". Aborts the run and closes the entry as `stopped`; a run that already ended has
nothing to abort, and the entry closes the same way. Either way no host becomes
known. No body. Returns the entry (200). 404 for an unknown id; 409 for an entry
already answered.

### Plugin tool changes

A plugin tool whose description or schema hashes differ from the ones stored
when it was first listed (or last marked seen) opens one change; listing the
same text again does not open another. The tool keeps working with its
setting. The new text is screened in the background; until that finishes,
`screen_score` is null. A change is:

| Field | Type | Meaning |
|---|---|---|
| `id` | string | The change. |
| `server_id`, `plugin` | string | The server and its name. |
| `tool` | string | The tool's name on the server. |
| `old_description`, `description` | string | The description before and now. |
| `schema` | string | The input schema now, as JSON text. |
| `screen_score` | number or null | The screen's highest score for the new text; null when not scored. |
| `screen_hit` | boolean | Part of the new text scored at or over the threshold. |
| `created_at` | string | When the change was seen, RFC 3339. |

### `GET /api/inbox/plugins`

Returns `{changes}` (200): the unseen changes, newest first.

### `POST /api/inbox/plugins/{id}/seen`

Marks a change seen: the new text and hashes become the tool's, so later
listings compare with them. No body; 204. 404 for an unknown id or a change
already seen. Publishes `inbox.count`.

### `GET /api/tripwires/counts`

Returns `{counts: [{tripwire, fired, fine}]}` (200), read from the audit log: for
each tripwire that has fired, how often it did and how often the answer was
"this was fine". Settings, Security shows them beside each switch.

## User instructions

All instruction routes require authentication. Agents have no tool that writes
instructions. Project metadata routes do not accept instruction fields.
Text is preserved as entered, including whitespace and Markdown. Each field
must be valid UTF-8 without NUL, at most 65536 bytes. Invalid text, missing or
null PUT fields, and unknown fields return 400. PUT replaces all fields in its
scope. Empty strings clear text. These routes do not change current runs.

### `GET /api/instructions`

Returns global instructions, with empty strings on a new database:

| Field | Type | Meaning |
|---|---|---|
| `about_me` | string | User's description of themselves |
| `rules` | string | User's standing rules |

### `PUT /api/instructions`

Requires `{about_me: string, rules: string}`. Returns the saved global
instructions (200). Both fields must be present.

### `DELETE /api/instructions`

Clears both global fields. Returns 204, including when already empty.

### `GET /api/projects/{id}/instructions`

Returns `{instructions: string, version: integer}` (200), with empty text and version 0 before a first write.
The project ID is required; an unknown project returns 404.

### `PUT /api/projects/{id}/instructions`

Requires `{instructions: string, version: integer}`. Returns the saved text and its new version (200). A stale version returns 409; no text is changed. Each write or clear advances the version. To overwrite after a conflict, read the current version and submit it with the desired text.
An unknown project returns 404. Other projects and global text stay unchanged.

### `DELETE /api/projects/{id}/instructions`

Clears project text. Returns 204, including when already empty. An unknown
project returns 404. Project metadata stays unchanged.

## Routines and wakeups

All routes require authentication. Times are RFC 3339 timestamps. A routine
response has these fields:

| Field | Type | Meaning |
|---|---|---|
| `id`, `name`, `description` | string | Routine identity and description. |
| `enabled` | boolean | Whether the scheduler may claim the routine. |
| `schedule_kind`, `schedule_expr`, `timezone` | string | `at` with an RFC 3339 time, or `cron` with five fields; an IANA time zone. |
| `schedule_words` | string | Description of the schedule. |
| `next_five` | array of timestamps | Up to five occurrences after the response time. |
| `next_run_at` | timestamp or null | Next occurrence stored for the scheduler. |
| `agent`, `project_id`, `prompt` | string | Agent, optional project ID, and prompt for each run. |
| `max_runtime_seconds`, `grace_seconds` | integer | Run timeout and missed-run grace. |
| `missed` | string | `run_once`. |
| `created_by` | string | `user` or the creating session ID. |
| `approved_at` | timestamp or null | Time the user approved the routine. |
| `warning` | object | `spans` contains byte `start`, `end` and `score` into the prompt; `max_score` is a number and `unscanned` is a boolean. |
| `last_run_at`, `last_outcome`, `last_reason` | timestamp or null, string, string | Latest run summary. |

### `GET /api/routines`

Returns `{routines: [...]}` (200).

### `POST /api/routines/preview`

Accepts `schedule_kind`, `schedule_expr`, and `timezone`. Returns
`{schedule_words: string, next_five: [timestamp, ...]}` (200), with up to
five occurrences after the request. Invalid schedules return 400. This route
does not save a routine.

### `GET /api/routines/{id}`

Returns one routine (200).

### `POST /api/routines`

Accepts `name`, `schedule_kind`, `schedule_expr`, `timezone`, `agent` and
`prompt`, plus optional `description`, `project_id`, `enabled`,
`max_runtime_seconds`, `grace_seconds` and `missed`. Returns the user-approved
routine (201). `enabled` defaults to false.

### `PATCH /api/routines/{id}`

Accepts the creation fields as optional changes and returns the routine (200).
Setting `enabled` to true approves it if needed.

### `POST /api/routines/{id}/approve`

Approves and enables the routine (200).

### `POST /api/routines/{id}/disable`

Disables the routine and keeps approval (200).

### `DELETE /api/routines/{id}`

Hides the routine and retains its history (204). An active run causes 409.

### `GET /api/routines/{id}/runs`

Returns `{runs: [...]}` (200). Each run has `id`, `session_id`, `scheduled_at`,
`outcome`, `reason`, `tokens`, `duration_ms`, `started_at` and `finished_at`.
`tokens`, `duration_ms` and `finished_at` can be null.

### `GET /api/wakeups`

Returns `{wakeups: [...]}` (200). Each has `id`, `session_id`, `agent`, `note`,
`due_at` and `state` (`pending` or `claimed`).

### `DELETE /api/wakeups/{id}`

Cancels a pending wakeup (204). A claimed or unknown wakeup returns 404.

The `wakeups_max` setting is an integer from 1 to 1000. It defaults to 20 and
limits pending and claimed wakeups for each continuing session.
