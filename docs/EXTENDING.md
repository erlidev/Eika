# Extending Eika

One section per extension point, each with a minimal example that compiles.
Registration is always explicit, in one registry file per extension point,
never from `init()`.

## Writing a skill for Eika

A skill is a directory with `SKILL.md` and optional resources. Use the
[Agent Skills specification](https://agentskills.io/specification). Eika uses
only its six frontmatter fields; it adds no fields of its own.

| Field | Purpose |
|---|---|
| `name` | Required. Use 1 to 64 lowercase letters, digits and single hyphens. Match the directory name. |
| `description` | Required. Use 1 to 1,024 characters to say what the skill does and when to use it. |
| `license` | Optional license name or reference. |
| `compatibility` | Optional environment requirements, up to 500 characters. |
| `metadata` | Optional map of strings to strings. |
| `allowed-tools` | Optional experimental field. Eika shows it but does not grant tools from it. |

Eika warns about some specification faults, including a missing name when a
directory name can be used, a name mismatch, long descriptions or compatibility
fields, unknown fields and a body over 500 lines. It rejects an invalid name,
missing description, missing frontmatter or unparseable YAML. Fix warnings
before you distribute a skill.

Put scripts, references and assets beside `SKILL.md`, for example:

```text
invoice-totals/
  SKILL.md
  scripts/totals.py
  references/rounding.md
```

The [invoice-totals fixture](../internal/skill/testdata/invoice-totals/) is a
complete example. Its `SKILL.md` names the task, CSV columns and script command.
The script totals lines by customer, rounds each line to cents with half-even
rounding, applies 19% VAT to each customer's net, and prints the totals. The
reference explains the same rule. To make a zip from the repository root:

```sh
cd internal/skill/testdata
zip -r invoice-totals.zip invoice-totals
```

A zip can instead have `SKILL.md` at its root. It can contain at most 200 zip
entries, be at most 5 MiB compressed and 20 MiB expanded, and have at most five
directory levels below the skill root. `SKILL.md` is limited to 64 KiB. Use
regular files only; symlinks, absolute paths and escaping paths are rejected.
Executable bits are kept only for files under `scripts/`.

On the Skills page, upload the zip, inspect the full source, file list, warnings
and screen results, then enable the skill. A credential pattern in any text file
rejects the install. The guard screens the description and `SKILL.md` body for
instructions; it marks hits but does not block them. It does not review scripts
or references. If it cannot answer, the page shows `unscanned`. Review the files
before enabling. A changed reinstall disables the skill; an identical reinstall
changes nothing. The enabled catalog has a 2,000-token limit.

Eika and workers see enabled, sound skills in their session preamble. An agent
calls `skill_use` with a name to load the body and resource list, or with a query
to search names and descriptions. The body is available without a computer.
To read resources or run scripts, a worker uses its computer at
`/skills/<name>/`; the mount is read-only. An existing session gets catalog
changes at its next compaction. If compaction removes a loaded body, the agent
can call `skill_use` again. No agent installs or edits skills.

## Adding a tool

Implement `tool.Tool` in `internal/tool/builtin/` (one file per tool) and add it
to the list in `internal/tool/builtin/registry.go`. Tools touch a computer only
through the `executor.Executor` in their call context; a tool that imports
`internal/computer`, or that reaches the filesystem with `os`, is a bug.

A tool is stateless: everything one call needs arrives in the `tool.CallContext`
and the arguments. Return an error only when the harness itself failed. A bad
argument, a missing file, or a command that exited non-zero is a `tool.Result`
with `IsError` set, which the model sees and can recover from.

```go
package builtin

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/erlidev/eika/internal/executor"
	"github.com/erlidev/eika/internal/tool"
)

// countLinesTool counts the lines of a file.
type countLinesTool struct{}

// Name identifies the tool to the model.
func (countLinesTool) Name() string { return "count_lines" }

// Description tells the model what the tool does.
func (countLinesTool) Description() string { return "Count the lines of a text file." }

// Schema describes the parameters of a count_lines call.
func (countLinesTool) Schema() json.RawMessage {
	return json.RawMessage(`{
  "type": "object",
  "properties": {
    "path": {"type": "string", "description": "Path relative to the computer root."}
  },
  "required": ["path"],
  "additionalProperties": false
}`)
}

// Call reads the file through the executor and counts its lines.
func (countLinesTool) Call(ctx context.Context, c tool.CallContext, raw json.RawMessage) (tool.Result, error) {
	var args struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(raw, &args); err != nil {
		return tool.Errorf("count_lines: %v", err), nil
	}
	data, err := c.Exec.ReadFile(ctx, args.Path, executor.ReadOpts{MaxBytes: 1 << 20})
	if err != nil {
		return tool.Errorf("count_lines %s: %v", args.Path, err), nil
	}
	return tool.Text(fmt.Sprintf("%d", strings.Count(string(data), "\n"))), nil
}
```

Register it in `internal/tool/builtin/registry.go`. To give an agent access,
add the name to its sorted tool list in `internal/agentdef/agents.go` and update
`web/e2e/harness/agents.ts`. Registration alone does not give an agent access.
An existing agent session gets the tool at its next compaction, which rebuilds
the tool list its snapshot pinned; removing a tool takes effect at once.
A legacy profile session can still choose any registered tool it can run.

Register the example as follows:

```go
func Registry() (*tool.Registry, error) {
	r, err := tool.NewRegistry(
		bashTool{},
		// the other built-ins
		countLinesTool{},
	)
	if err != nil {
		return nil, fmt.Errorf("build built-in tool registry: %w", err)
	}
	return r, nil
}
```

Test it through `executor/local`, which runs against a temporary directory:
`internal/tool/builtin/builtin_test.go` holds the fixture and
`example_test.go` keeps this example compiled. A tool that produces output
while it runs reports it with `c.Output(ctx, chunk)`, which becomes a
`tool.output` event.

Put every bound a tool applies in `internal/tool/builtin/limits.go`, so that one
file answers "how much can a tool return". File tools use `ReadFile` with an
explicit byte limit and `WriteFile` for atomic replacement. They never open a
harness path. See [the file tool contract](api/tools.md) for their validation
and edit rules.

A tool that needs no computer, because it only makes a network call or asks
the user something, can also be offered in a chat. Say so by implementing
`tool.Standalone`; its `CallContext.Exec` is then nil in a chat, and the tool
works without it or answers the model with what it cannot do there. This is
web_search's, in `internal/tool/builtin/web.go`:

```go
// Standalone marks web_search as a tool a chat may offer: a search is a
// network call the harness makes.
func (webSearchTool) Standalone() {}

var _ tool.Standalone = webSearchTool{}
```

A tool that says nothing needs a computer and never reaches a chat. Add it to
the list in `TestOnlyToolsThatNeedNoComputerAreStandalone`, which is what
keeps a file or command tool from being marked by mistake. The chat's Tools
panel lists it with a switch as soon as it is registered.

Implement `tool.AgentOnly` for a tool that only an agent definition may offer.
Legacy profiles and sessions cannot list or select it. Add the tool to each
agent definition that needs it.

A tool that belongs to a service rather than to Eika needs no code here: run
it as an MCP server and add the server under Settings, MCP. Its tools reach
runs as `mcp__<server>__<tool>`, built by `internal/mcp` from what the server
lists, and obey a profile's or a session's tool choice like a built-in; a
choice can also take every tool of a server with `mcp__<server>__*`, which
`toolChosen` in `internal/server/tools.go` resolves. Do not add a
built-in with a name that starts with `mcp_`: the server treats that prefix
as the pool's (`isMCPTool` in `internal/server/tools.go`).

## Adding a provider

Implement `provider.Provider` in `internal/provider/<name>/` and register it in
`internal/provider/registry.go`. Providers and models are not declared in
code or configuration: the user adds them in the web UI, and each provider
row names its kind. The server builds a client for one run, probe, or test by
calling the kind's constructor with a `provider.Endpoint`, the row's base URL
and its key opened from the database, and drops the client afterwards.

A kind speaks one or more protocols (`provider.API`: `chat` for Chat
Completions, `responses` for the stateless Responses API), with a constructor
for each. The `openai` kind has both, `openai.New` and `openai.NewResponses`,
and the provider row's `api` picks one: `Endpoint.API` carries it, and
`Endpoint.Hosted` says the endpoint is a hosted API, which takes only the
request fields its specification defines. A kind that speaks one protocol
registers no constructor for the other, and the registry refuses to build it.
Both protocols of a kind implement `provider.Provider`, so nothing above the
provider sees which is in use: they must therefore map the same things (the
list below), classify failures the same way, and share what does not differ
(the HTTP client, `ChatBody`, the model list), as `openai.Responses` borrows
them from `openai.Provider`.

A provider converts a `provider.Request` into a stream of `provider.Event`
values and never leaks a vendor SDK type upwards. It closes the channel after a
`KindDone` or `KindError` event and stops when the context is cancelled. The
request names the model by the endpoint's identifier. Retrying is the agent
loop's job: classify a failure as a `provider.Error` and let the loop decide.

Two rules of the loop reach a provider. A tool call it relays carries the
backend's own id in `ToolCall.ID`; the loop replaces it with an id of its own
and keeps the backend's in `WireID`, so a request must send `ToolCall.Wire()`
for a call, and translate the `ToolCallID` of a result with
`provider.WireToolCallIDs`, never send `ID`. And the loop aborts a call whose stream is silent: read the response
through a client from `provider.NewHTTPClient`, which reports every arrival of
bytes, or call `provider.Progressed(ctx)` yourself when bytes arrive that no
event shows.

A provider also implements `provider.ChatEncoder` (`ChatBody`) so that the
token counter can render what it sends. The body must come from the same
code that builds the request `Stream` posts, not a second serialiser: the
counter posts it to the server's own rendering route, and anything left out of
it is something the count does not see. A provider of another protocol returns
the equivalent Chat Completions body.

A new tokenizer route is a case in `counter.Routes` (`Level`, `Text`, and
`Prompt` or `Request` if the server renders a chat request), a probe that finds
it (`probe.Counting`), and a fixture; mark it unverified until a server of that
kind is on the bench. `counter.Source` is the interface to implement for
anything that is not HTTP; `providertest.TokenServer` is the fake.

A provider whose endpoint can list its models also implements
`provider.Lister`. The setup screens call it to offer models to tick, with
the context sizes it reports; without it, the user types model identifiers.

```go
package echo

import (
	"context"

	"github.com/erlidev/eika/internal/provider"
)

// Provider answers with the last user message, for local experiments.
type Provider struct{ endpoint provider.Endpoint }

// New returns a Provider on one endpoint.
func New(e provider.Endpoint) (provider.Provider, error) {
	return &Provider{endpoint: e}, nil
}

// Stream echoes the last message back as one text delta.
func (p *Provider) Stream(ctx context.Context, req provider.Request) (<-chan provider.Event, error) {
	out := make(chan provider.Event)
	go func() {
		defer close(out)
		text := ""
		if n := len(req.Messages); n > 0 {
			text = req.Messages[n-1].Content
		}
		for _, e := range []provider.Event{provider.TextDelta(text), provider.Done("stop")} {
			select {
			case out <- e:
			case <-ctx.Done():
				return
			}
		}
	}()
	return out, nil
}

// Models lists the one model this provider serves.
func (p *Provider) Models(context.Context) ([]provider.ModelInfo, error) {
	return []provider.ModelInfo{{ID: "echo", ContextWindow: 8192, MaxOutput: 1024}}, nil
}
```

Register it in `internal/provider/registry.go`. Constructors are parameters of
`NewRegistry` because every provider package imports `provider`, so the registry
file cannot import them back:

```go
func NewRegistry(openAIChat, openAIResponses, echo Constructor) *Registry {
	return &Registry{kinds: map[string]kind{
		"openai": {chat: openAIChat, responses: openAIResponses},
		"echo":   {chat: echo},
	}}
}
```

`GET /api/providers` then lists the kind and `POST /api/providers` accepts it.
The UI's provider form creates OpenAI-compatible providers only, so offering
the new kind there means giving `web/src/features/providers/presets.ts` a
preset for it and sending its kind from `ProviderForm.tsx`.

An endpoint's kind (`openai`) is not its backend. To make the probe recognise
a new inference server, add a method to `internal/provider/probe` beside
`llamacpp.go`, `vllm.go`, `sglang.go` and `tabby.go`: it reads the server's
description route, returns a `Result` (backend, slots, KV cache, window,
counting) and says `false` when the route is not that server's, so the next
identifier runs. Add the backend to `Backend`, to the `backend` check of the
`providers` table (a new migration), to `backends` in
`web/src/api/types/providers.ts` and to `backendLabels` in
`web/src/features/providers/endpoint.ts`. Put its responses under
`probe/probetest/testdata/<name>/`, marked recorded or unverified in that
folder's README, and a constructor in `probetest`. A field the server does not
state is the documented default or `unknown`, never a guess.

A new protocol of an existing kind that an endpoint may or may not take is
chosen per provider row, so it needs a check that tells the two apart:
`probe.CheckResponses` is the Responses one (a streamed tool-call round trip
with the reasoning item sent back, usage with cache metrics, exact counting),
run by `server/providers_responses.go` and recorded in
`capabilities.responses`. It asks the user's model, so it runs only when a
probe needs it. A backend feature that helps only when the server behaves a
certain way, and whose behaviour the server does not state, is gated the same
way: `probe.CheckSlotAffinity` measures whether naming a llama.cpp slot keeps a
prefix there, `capabilities.slot_affinity` records it, and
`server/providers_slots.go`'s `takesSlotHints` is the one rule that lets the
queue place calls by slot and the client send `id_slot`. A backend that takes
slot hints too adds itself to `namesSlots` and to the client's field, in the
`openai` package's `slot.go`. Record each backend's streams in
`internal/provider/testdata/responses/<backend>/`, marked recorded or
unverified in the README there.

Test a provider against an `httptest` server that serves its wire format, as
`internal/provider/openai/openai_test.go` and `responses_test.go` do. Test
everything that consumes a provider with `provider/providertest`, the scripted
fake.

What a provider maps from the request:

- `Request.Sampling`: temperature, top_p, top_k, min_p, penalties, seed,
  stop, max output, reasoning effort. Nil means the endpoint's default, so
  send a field only when set; one the wire format lacks goes in the
  endpoint's extension or is left out.
- `provider.EffortNone` turns thinking off, in the field
  `Request.ThinkingSwitch` names, or however the API disables thinking.
- Emit `KindReasoningDelta` for reasoning always; the agent streams it and
  stores it in `Message.Reasoning`. When `preserve_thinking` is on, send
  stored reasoning back on later assistant messages. A protocol whose
  reasoning is an item the endpoint must be sent back as it returned it (the
  Responses API, where a hosted API's item is encrypted) emits each as a
  `KindReasoningItem` event holding the item's JSON untouched; the agent keeps
  them in `Message.ReasoningItems`, and the provider sends them back as they
  are. A message from a protocol that has no item has only its text, so a
  provider must accept a message of either origin and send a valid request:
  Chat Completions sends the text, a Responses provider builds an item from the
  text for a server on the user's hardware and sends nothing for a hosted API,
  which refuses an item it did not return. An item with nothing after it in its
  message (a response cut off in its reasoning) is not sent to a hosted API.
- Report why a response ended in `KindDone`'s stop reason, and `length` when
  the output limit cut it off: the agent keeps what arrived, drops any tool
  call the response was in the middle of, and ends the turn. An endpoint that
  never says so (llama.cpp reports a response cut off by `max_output_tokens` as
  completed) is told by its output count reaching the limit the request set.
- Classify a failure as a `provider.Error`: retryable for a transport failure,
  a timeout, a rate limit and a server error, never for a refusal. Put the
  endpoint's own wording, and its error code, in the text, since
  `provider.ContextOverflow` matches an overflow by what the endpoint says
  (`context_length_exceeded`, `exceeds the available context size`).
- `Message.Images` on a user message: PNG or JPEG data with its size, sent
  only to a model with image input (the agent replaces them with a note for
  any other). Send them the way the API takes pictures, before the text.
  `ModelInfo.ImageInput` says a listed model reads images, when the endpoint
  says so.
- Emit `KindUsage` as soon as the endpoint reports usage, with
  `Event.Timings` when it measures its own speed (token count and
  milliseconds per phase; see `openai/timings.go`). Leave an unmeasured phase
  zero: the agent times generation itself.
- Fill `Event.Usage` with the counts the endpoint states and leave the rest
  not reported: a `provider.Count` is a number or nothing, and nothing is not
  0. Read a Chat Completions chunk with `provider.ChatUsage` and a Responses
  event with `provider.ResponsesUsage`; a protocol with other fields gets a
  reader beside them that keeps each field's meaning (`Usage` says what they
  are) and a fixture per backend in `internal/provider/testdata/usage`, marked
  unverified in its README unless it was recorded.

## Adding a search backend

A search backend is a web provider in the failover chain (SearXNG, Exa,
Tavily, Brave, Marginalia) or a source the model names in `web_search`'s
`source` argument (Wikipedia, arXiv, the GitHub searches). Both implement
`search.Searcher` in `internal/search/<package>/` and register in
`internal/search/registry.go`. Search runs in the harness, not in a sandbox,
because it is a network call rather than a filesystem or process action.
Wire each hosted backend to the shared guarded client in `server.buildSearch`.
It checks Sentry on each request and uses netguard for outbound connections.

A searcher only speaks its backend's wire format. It returns at most
`q.Limit` results, reduced to `search.Result`, with descriptions passed
through `search.Clean`. The Engine does everything else: the key, quotas,
cooldowns, pacing, caching, deduplication, and what the model reads. Build
requests with `search.Get` or `search.Post` and send them with `search.JSON`
(or `search.Do` for a body that is not JSON): they identify Eika, apply the
timeout, bound the body, and turn a failed status into a `*search.HTTPError`
that carries the header, which is how a `Retry-After` becomes a cooldown.
Refuse a query you can tell will fail with `search.Errorf`, before spending a
request.

A keyed web provider, whose key the user enters in the Search tab:

```go
package web

import (
	"context"
	"net/http"
	"net/url"
	"strconv"

	"github.com/erlidev/eika/internal/search"
)

// Kagi searches Kagi's search API. It needs a key.
type Kagi struct{ client *http.Client }

// NewKagi returns a Kagi provider.
func NewKagi(client *http.Client) *Kagi { return &Kagi{client: client} }

// Search runs the query on Kagi's search API.
func (k *Kagi) Search(ctx context.Context, q search.Query) ([]search.Result, error) {
	params := url.Values{"q": {q.Text}, "limit": {strconv.Itoa(q.Limit)}}
	req, err := search.Get(ctx, "https://kagi.com/api/v0/search?"+params.Encode())
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bot "+q.Key)
	var body struct {
		Data []struct {
			T       int    `json:"t"`
			URL     string `json:"url"`
			Title   string `json:"title"`
			Snippet string `json:"snippet"`
		} `json:"data"`
	}
	if err := search.JSON(ctx, k.client, req, &body); err != nil {
		return nil, err
	}
	var out []search.Result
	for _, d := range body.Data {
		if d.T == 0 { // 0 is a search result; other types are related searches
			out = append(out, search.Result{Title: d.Title, URL: d.URL, Description: search.Clean(d.Snippet)})
		}
	}
	return out, nil
}
```

Register it with one entry in `Registry`, and add its field to
`search.Searchers`, which the wiring fills in
`internal/server/composition.go` (`Kagi: web.NewKagi(client)`), because
this package cannot import the backends that import it:

```go
{Name: "kagi", Searcher: s.Kagi, Web: true, Key: "kagi", KeyRequired: true, Limit: Limit{Month: 100}},
```

`Name` is what the settings and the API store, so it never changes once
shipped. `Web` puts it in the chain; its position in `Registry` is its place
in the default order, and the user reorders from there. `Key` names the key
it is sent in `q.Key`; `PUT /api/search/keys/kagi` accepts it from then on,
and the Search tab lists it (give it a label in
`web/src/features/search/search.ts`). `Limit` is its default quota, which
`search_limits` overrides. A source leaves `Web` false and names itself in
`web_search`'s `source` enum in `internal/tool/builtin/web.go`; `Bucket`
makes it count against a quota, `Pool` caches a larger pool so a repeated
query is free, and `Interval` spaces its requests for a backend that asks
for it, as arXiv does.

Test a backend with `searchtest.Client`, which answers requests in-process
and records them; `internal/search/web/example_test.go` holds this example
and its test. `searchtest.New` is a scripted searcher for testing whatever
consumes one.

## Adding a utility task

A utility task is a small job the harness gives a model for itself, outside
any run: naming a session is one. A task never names a model. It runs on a
model class (`deep`, `main`, `fast`, or `decision`), and the user assigns each
class a model in Settings, General (the `model_classes` setting). Pick the
class by what the task needs: `fast` for a small job, `main` for most work,
`deep` for hard reasoning. A class with no model falls back (`deep` and
`fast` to `main`), and a task with no model at all does not run. A task is a
function in its own file of `internal/utility` that sends one request with
`Model.request`, which turns thinking off the way a run does:

```go
package utility

import (
	"context"
	"strings"

	"github.com/erlidev/eika/internal/provider"
)

// SummaryPrompt is the system prompt of the run summary task.
const SummaryPrompt = "Summarise what the assistant did in one sentence. Respond with only the summary."

// Summary asks m for a one-sentence summary of a run's last answer.
func Summary(ctx context.Context, m Model, answer string) (string, error) {
	reply, _, err := provider.Complete(ctx, m.Provider, m.request(SummaryPrompt, truncate(answer, 8000), 256))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(reply), nil
}
```

Every model call goes through the inference queue (`internal/inference`), and
a task is no exception: the server holds a lease around the call, at the
priority the task deserves (`maintenance` for work nobody waits for, which runs
only on an idle pool; `interactive` when a person is waiting), and the call's
time limit starts inside the lease. `titles.ask` in `internal/server/titles.go`
is the pattern: `s.queue(ctx).Do(ctx, callNeed(row, inference.Maintenance,
class, tokens), func(ctx context.Context, _ *inference.Lease) error {...})`,
with `tokens` the call's predicted prompt plus its largest answer (see
`utility.TitleTokens`). `s.utilityClient` also returns the provider row the
pool comes from. `internal/modelcalls_test.go` fails on a file that sends a
model request without being listed there, with the reason it holds a lease.

The server calls it where its trigger happens: `resolveClass` in
`internal/server/classes.go` returns the model of the class the task runs on
(false for none), with the fallbacks applied, and `s.utilityClient` builds
it. A task with a rule of its own for when to skip, as titles have, wraps
that in a method beside its trigger, as `titleModel` does. A task that must
not hold up a request runs in a goroutine with an owner that `Server.Close`
stops, as `titles` in `internal/server/titles.go` does. Test the function
with `providertest`, as `internal/utility/title_test.go` does, and the
trigger with a `docker`-tagged server test. The classes need no UI change; a
new class is a decision of its own: add it to `modelClasses` in `classes.go`
with its kind and fallback, to `classInfo` in
`web/src/features/settings/classes.ts`, to the `model_classes` row in
`docs/api/http.md`, and mirror it in the mock harness's `classView`.

## Using a custom sandbox image

A computer runs the image the sandbox image setting names (Settings,
General; `eika-sandbox:latest` by default), but a `computer.Spec` can
override it per computer with an image name. Any image works: the harness copies its own static `eikad` binary into
the container at `/usr/local/bin/eikad` before starting it and uses that as the
entrypoint, so an image needs no Eika-specific content at all.

An image needs:

- a shell at `/bin/sh`, because `exec` with `shell` uses it,
- `/home/eika`, which is where the computer's volume is mounted and where its
  commands start. It need not exist in the image, and need not belong to the
  user: the harness makes the user its owner before the container starts. What
  the image holds there is copied into a new volume once, so a tool the image
  installs belongs elsewhere, such as `/opt`: a computer that is made again
  over an old volume has the old directory, not the new image's,
- nothing for the user: the container runs as uid and gid 1000, because a
  sandbox never runs as root, whether or not the image has a user by that
  uid. `HOME` is `/home/eika`.

A sandbox container drops all Linux capabilities and runs with
`no-new-privileges`, so an image that needs to install packages at run time
will not work; install them at build time. When the computer's egress is
restricted, its tools reach the internet only through the harness's proxy,
which they find in `HTTP_PROXY` and `HTTPS_PROXY`; a tool in the image that
ignores those variables reaches nothing, and pre-installing what it would
download is the way around that.

Name an existing image:

```go
cx, err := host.Create(ctx, computer.Spec{Image: "node:22-bookworm"})
```

Build an image of your own with `docker build` and name it the same way. Start the computer with
`host.Start`, then take its executor with `host.Executor(cx)`; every tool call
goes through that.

To change the default image for every computer, set it under Settings,
General. To use Eika's own image as a base, extend `sandbox/Dockerfile` and
rebuild it with `docker compose build sandbox-image` or `make sandbox`.

## Adding a migration

Write one file in `internal/store/migrations/`, named `NNNN_what_it_does.sql`
with the next free number. It is embedded into the binary and applied in file
name order, in a transaction, the next time `store.Open` runs. Migrations are
applied once and never edited afterwards: `schema_migrations` records the file
name without its extension, so changing a file that a database already carries
changes nothing. Correct a mistake with another migration.

`0001_baseline.sql` is the schema as phase 0 of `docs/PLAN.md` left it. Never
edit it: every change after it is a file of its own, as `0002` is.

Tables live in schema `core`, which `store.Open` creates and sets as every
connection's `search_path`, so a migration names tables without a schema.

```sql
-- internal/store/migrations/0003_session_labels.sql
ALTER TABLE sessions ADD COLUMN label text NOT NULL DEFAULT '';

CREATE INDEX sessions_label_idx ON sessions (label) WHERE label <> '';
```

Add the column to the domain struct and to the column list its queries share,
in the same change:

```go
// internal/store/sessions.go

const sessionColumns = `id, computer_id, title, head_entry_id,
	label, created_at, updated_at`
```

Then update the schema table in `docs/ARCHITECTURE.md` and cover the new
behavior in `internal/store` or `internal/session`. Those tests carry the
`docker` build tag and run against a real PostgreSQL: `storetest.Main` uses
`EIKA_TEST_DATABASE_URL` when it is set and starts a throwaway `postgres:16`
container otherwise, and `storetest.Open` hands each test a migrated database
of its own.

```
go test -tags docker ./internal/store/... ./internal/session/...
```

## Adding an API endpoint

One file per resource in `internal/server/`, one registration in
`internal/server/routes.go`, one entry in `docs/api/http.md`. Everything under
`/api` is behind authentication already, a sign-in session or the API token,
so a handler never checks it.

A handler reads its input, calls the packages that do the work, and writes one
of two things: a JSON body with `writeJSON`, or an error with `s.fail`. It
never writes a status code by hand except `204`.

This example exposes the session label the migration above added.

```go
// internal/server/labels.go
package server

import (
	"net/http"
	"strings"
)

// maxLabel bounds a label, because everything the API accepts is small.
const maxLabel = 64

// labelResponse is the body of GET and PUT /api/sessions/{id}/label.
type labelResponse struct {
	SessionID string `json:"session_id"`
	Label     string `json:"label"`
}

// setLabelRequest is the body of PUT /api/sessions/{id}/label.
type setLabelRequest struct {
	Label string `json:"label"`
}

// handleSessionLabel returns what the user filed a session under.
func (s *Server) handleSessionLabel(w http.ResponseWriter, r *http.Request) {
	sess, err := s.deps.Store.Session(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err) // store.ErrNotFound becomes a 404
		return
	}
	writeJSON(w, s.log, http.StatusOK, labelResponse{SessionID: sess.ID, Label: sess.Label})
}

// handleSetSessionLabel files a session under a label.
func (s *Server) handleSetSessionLabel(w http.ResponseWriter, r *http.Request) {
	req, err := decodeJSON[setLabelRequest](r)
	if err != nil {
		s.fail(w, r, err) // a malformed body is already a 400
		return
	}
	label := strings.TrimSpace(req.Label)
	if len(label) > maxLabel {
		s.fail(w, r, invalidf("a label may be at most %d bytes", maxLabel))
		return
	}
	if err := s.deps.Store.SetSessionLabel(r.Context(), r.PathValue("id"), label); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, s.log, http.StatusOK, labelResponse{SessionID: r.PathValue("id"), Label: label})
}
```

Register both in `resourceRoutes`, which holds every route that reads or
writes the database:

```go
// internal/server/routes.go, in resourceRoutes
api.HandleFunc("GET /api/sessions/{id}/label", s.handleSessionLabel)
api.HandleFunc("PUT /api/sessions/{id}/label", s.handleSetSessionLabel)
```

Rules that keep the surface one surface:

- Request and response types live next to the handler, with `snake_case` JSON
  tags, and are named `<thing>Request` and `<thing>Response`.
- `decodeJSON` bounds the body and rejects unknown fields, so a client and a
  harness that disagree find out instead of losing a field silently.
- Failures go through `s.fail`, which produces the one error shape,
  `{"error":{"code","message"}}`. `invalidf`, `notFoundf`, and `conflictf` are
  for a handler's own rules; the sentinel errors of `store`, `computer`,
  and `builtin` map themselves in `statusOf`. Add a new sentinel there
  rather than mapping it in a handler.
- A handler that needs a computer's files gets an executor with
  `s.executorFor`, which refuses a computer that is not running. A run gets
  one with `s.fleet.runExecutor`, which starts a stopped `home` computer first. The server
  reaches a computer no other way.
- New dependencies belong in `Deps`, as an interface declared in `server` when
  a test has to stand in for them.

Add both routes to `routeWire` in `internal/server/contract_test.go` with
their status and wire types, then run `make contract` to write them into
`docs/api/contract.json`. `TestContractCoversEveryRoute` fails until a route
routes.go registers is in the table, and every handler test checks the
responses it gets against the contract, so a wrong type there fails too:

```go
// internal/server/contract_test.go, in routeWire
"GET /api/sessions/{id}/label": {status: http.StatusOK, response: labelResponse{}},
"PUT /api/sessions/{id}/label": {status: http.StatusOK, request: setLabelRequest{}, response: labelResponse{}},
```

A type with a `MarshalJSON` of its own needs a stand-in in `standIns` there,
since reflection cannot see what it writes.

Tests go in `internal/server/api_docker_test.go` and use the fakes in
`fakes_docker_test.go`: a real database from `storetest` and a computer host
backed by temporary directories. A method added to `Computers` is added to
`fakeHost` too; its `Process` starts what the test sets in `process`, which is
how `mcp_docker_test.go` runs a scripted stdio MCP server
(`internal/mcp/mcptest`) in a computer.

```
go test -tags docker ./internal/server/...
```

If the UI calls the route, serve it in the mock harness, in the resource's
file under `web/e2e/harness/routes/`, and add a request for it to
`web/e2e/harness/mock.test.ts`, which checks the mock against the contract
route by route. A route the UI never calls goes in `unmocked` there instead.

## Adding an event type

Add the type name constant to `internal/event/event.go`, the payload struct to
`internal/event/payload.go`, and the matching entries to `docs/api/events.md`
and `web/src/api/events.ts` in the same change. The envelope (`Type`, `Topic`,
`Time`, `Payload`) never changes per event type.

Payload structs live in `internal/event` rather than in the package that emits
the event, so that the server and the frontend decode events without importing
the agent loop, and so that one file lists the whole protocol. JSON tags are
`snake_case`.

```go
// internal/event/event.go

// TypeCompactionStart reports that a conversation is being compacted.
const TypeCompactionStart = "compaction.start"
```

```go
// internal/event/payload.go

// CompactionStart is the payload of a compaction.start event: the oldest part
// of the conversation is being summarized.
type CompactionStart struct {
	RunID string `json:"run_id"`
	// Reason is manual, threshold, or overflow.
	Reason string `json:"reason"`
	// TokensBefore is the estimated size of the context being compacted.
	TokensBefore int `json:"tokens_before"`
}
```

Emit it with `event.New(event.TypeCompactionStart, event.SessionTopic(id), payload)`
and hand the result to an `event.Emitter`. The bus is one, so an event emitted
anywhere reaches every client subscribed to its topic. Mirror the type name in
`eventTypes` in `web/src/api/events.ts`, or `parseEvent` rejects it.

Add the type to `eventPayloads` in `internal/server/contract_test.go` and run
`make contract`. `TestContractCoversEveryEvent` fails until every constant is
listed there, and the mock harness then holds any event it plays of that type
to the payload's shape.

## Adding a page

A page is a route and an entry in the shell's navigation. Write the page in
the feature that owns its data (`features/chat` is the model), export it from
the feature's `index.ts`, then add a route under the shell in
`web/src/app/App.tsx` and one entry to `pages` in `web/src/app/pages.ts`.
Chat is imported as usual because the app opens on it. Every other page is
loaded the first time it is visited, so it stays out of the main bundle: the
shell shows a notice while its chunk loads. Anything else the shell needs from
the feature, such as a badge count or an event hook, is imported from a file
of its own (`features/inbox/queries`), never from an `index.ts` that also
exports the page, or the page comes back into the main bundle.

```tsx
// web/src/app/App.tsx
const ActivityPage = lazy(() =>
  import("@/features/activity").then((m) => ({ default: m.ActivityPage })),
);

<Route element={<Shell />}>
  <Route index element={<ChatPage />} />
  <Route path="/activity" element={<ActivityPage />} />
</Route>
```

```ts
// web/src/app/pages.ts
export const pages: readonly Page[] = [
  { id: "chat", title: "Chat", path: "/", icon: MessageCircle, bar: true },
  { id: "activity", title: "Activity", path: "/activity", icon: Activity, bar: true },
];
```

The rail, the bottom bar and the header's title follow from the array. `bar: true` puts a page in the phone's bottom bar (design: Chat, Activity, Inbox); the others go in its More sheet. Add a
page only when its feature exists: a page that is not built is absent, not
disabled. The page fills the shell's `main`, which is a flex column, and
scrolls inside itself.

## Adding a tool renderer

A tool call is drawn as a collapsible card: a header the registry fills with a
one-line summary, and a body the renderer owns. A tool with no renderer falls
back to formatted JSON, so writing one is an improvement, never a requirement.

Renderers live in `web/src/features/session/renderers/`. A renderer is a
`summary` function and a `Body` component over the same `ToolItem`, which
carries the call's arguments, the output it streamed, and its result:

```tsx
// web/src/features/session/renderers/renderers.tsx
import { FieldList, ResultBlock } from "@/features/session/renderers/parts";
import { stringArg } from "@/features/session/renderers/registry";
import type { ToolRenderer, ToolRendererProps } from "@/features/session/renderers/registry";
import { firstLine } from "@/lib/format";

/** countLinesRenderer shows the file the example tool counted, and its count. */
const countLinesRenderer: ToolRenderer = {
  summary: (call) => firstLine(stringArg(call, "path")),
  Body: ({ call }: ToolRendererProps) => (
    <div className="space-y-2">
      <FieldList fields={[["path", stringArg(call, "path")]]} />
      <ResultBlock call={call} label="line count" />
    </div>
  ),
};
```

Read arguments with the helpers in `registry.ts` (`stringArg`, `numberArg`,
`boolArg`, `args`) rather than reaching into `call.arguments`: a model can send
anything, including malformed JSON the harness quotes as a string, and the
helpers answer with an empty value instead of throwing. Read a tool's
structured result the same way, with `detail(call, "exit_code")`.

Register it under the tool's name, which is the name the Go tool reports:

```ts
export const toolRenderers: Record<string, ToolRenderer> = {
  bash: bashRenderer,
  // ...
  count_lines: countLinesRenderer,
};
```

A body with more than a few lines of markup belongs in a file of its own that
exports only the component, as `WebRenderer.tsx` does for `web_search` and
`web_fetch`; `renderers.tsx` keeps the summary and names the body.

Two rules. The summary is one short line: it is truncated, not wrapped. The
body must render a call that has not finished, because `tool.call` arrives
before any output does; `ResultBlock` already says "running…" for you.

## Built-in agent definitions

`internal/agentdef/agents.go` is the registry. Add Markdown under `prompts/`
and a definition in `Builtins`. Only include tools registered in
`tool/builtin/registry.go`. Add a forward migration for the allowed names in
`core.agents`; update the mock fixture in `web/e2e/harness/agents.ts`.
Definitions cannot be added through the API. Class and system prompt are the
only user overrides. Compaction has summary, update and turn-prefix prompts.

This reads the definition with the user's optional values applied:

```go
package example

import "github.com/erlidev/eika/internal/agentdef"

// Worker returns the built-in worker with the supplied overrides.
func Worker(o agentdef.Override) (agentdef.Definition, error) {
    if err := o.Validate(); err != nil {
        return agentdef.Definition{}, err
    }
    d, _ := agentdef.Lookup("worker")
    return o.Apply(d), nil
}
```

Run `go test ./internal/agentdef` for definition and capability checks. Store
and handler tests use the `docker` tag. Run `make contract` after wire changes.

Subagent `ask_user` calls use `Deps.QuestionRelay`, bound by `agentToolRegistry`.
The relay parks the lifecycle service and posts a home notice. Return false
only for legacy sessions, which keep the `Questions` broker. Do not register
subagent questions in that broker: only Eika answers them with `subagent_message`.

Home runs use `Options.Refresh.Message` to mark stale question notices just
before an unstored message reaches the model. Keep the notice ids when changing
the context so the existing delivery book can record each notice once.
