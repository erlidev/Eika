package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/erlidev/eika/internal/provider"
	"github.com/erlidev/eika/internal/provider/counter"
	"github.com/erlidev/eika/internal/tool"
)

// bytesPerToken is how many bytes EstimateTokens counts as one token. It is
// the usual rule of thumb for English prose and code; a tokenizer is not
// worth carrying for a figure the provider measures after the call.
const bytesPerToken = 4

// EstimateTokens estimates how many tokens text costs, at four bytes to a
// token. It sizes the parts of a request (a section, a tool, a message) for
// the Context inspector and for where a compaction cuts; the size of a whole
// request, which the window is judged by, comes from the session's counter.
func EstimateTokens(text string) int {
	return (len(text) + bytesPerToken - 1) / bytesPerToken
}

// SectionKind names the part of the system prompt a Section is.
type SectionKind string

// The parts of a system prompt, in the order they appear.
const (
	// SectionBase is the base prompt: ChatPrompt, or the Options.BasePrompt
	// that replaces it.
	SectionBase SectionKind = "base"
	// SectionInstructions is Options.Instructions.
	SectionInstructions SectionKind = "instructions"
	// SectionPreamble is the session snapshot.
	SectionPreamble SectionKind = "preamble"
	// SectionMemory is the memory section that ends the snapshot. Its text
	// is part of the stored preamble; it is listed apart for inspection.
	SectionMemory SectionKind = "memory"
)

// Section is one named part of the system prompt. A system prompt is its
// sections' texts joined by a blank line.
type Section struct {
	Kind SectionKind `json:"kind"`
	// Text is exactly what the section adds to the system prompt.
	Text string `json:"text"`
	// Tokens is the estimated size of Text.
	Tokens int `json:"tokens"`
}

// ToolSource says where a tool the model is offered comes from.
type ToolSource string

// The places a tool can come from.
const (
	// ToolBuiltin is a tool the harness itself implements.
	ToolBuiltin ToolSource = "builtin"
	// ToolMCP is a tool an MCP server offers.
	ToolMCP ToolSource = "mcp"
)

// mcpToolPrefix begins the name of every tool that reaches an MCP server:
// mcp__<server>__<tool> for a server's own tools, and mcp_list_resources and
// mcp_read_resource for the ones that read servers' resources. No built-in
// tool name starts with it.
const mcpToolPrefix = "mcp_"

// sourceOf reports where the tool named name comes from.
func sourceOf(name string) ToolSource {
	if strings.HasPrefix(name, mcpToolPrefix) {
		return ToolMCP
	}
	return ToolBuiltin
}

// ToolSchema is one tool definition as a request sends it.
type ToolSchema struct {
	provider.ToolDef
	Source ToolSource `json:"source"`
	// Tokens is the estimated size of the definition's JSON.
	Tokens int `json:"tokens"`
}

// Parameters are what a request sends beside its content.
type Parameters struct {
	// Model is the model's identifier on its endpoint.
	Model string `json:"model"`
	// Sampling is every sampling parameter the request sends; a nil field
	// is left to the endpoint.
	Sampling provider.Sampling `json:"sampling"`
	// ThinkingSwitch is the field that carries the effort "none".
	ThinkingSwitch provider.ThinkingSwitch `json:"thinking_switch,omitempty"`
	// PreserveThinking says whether earlier reasoning is replayed.
	PreserveThinking bool `json:"preserve_thinking"`
	// ImageInput says whether the images in the conversation are sent. When
	// it is false each message says in words that its images were left out.
	ImageInput bool `json:"image_input"`
}

// Context is one model request as the agent assembles it: the system prompt
// by section, the tool schemas, the messages exactly as sent, and the
// parameters. A run's model call and Preview build it with the same code,
// and Request turns it into what the provider receives.
type Context struct {
	Sections []Section    `json:"sections"`
	Tools    []ToolSchema `json:"tools"`
	// Messages are the conversation as the provider receives it: no
	// metrics, and reasoning only when PreserveThinking replays it.
	Messages []provider.Message `json:"messages"`
	// MessageTokens is the estimated size of Messages.
	MessageTokens int `json:"message_tokens"`
	// MessageSizes is the estimated size of each of Messages, in order.
	MessageSizes []int      `json:"message_sizes"`
	Parameters   Parameters `json:"parameters"`
}

// System returns the system prompt the sections make.
func (c Context) System() string {
	texts := make([]string, len(c.Sections))
	for i, s := range c.Sections {
		texts[i] = s.Text
	}
	return strings.Join(texts, "\n\n")
}

// Request returns the provider request c describes.
func (c Context) Request() provider.Request {
	var tools []provider.ToolDef
	for _, t := range c.Tools {
		tools = append(tools, t.ToolDef)
	}
	return provider.Request{
		Model:            c.Parameters.Model,
		System:           c.System(),
		Messages:         slices.Clone(c.Messages),
		Tools:            tools,
		Sampling:         c.Parameters.Sampling,
		ThinkingSwitch:   c.Parameters.ThinkingSwitch,
		PreserveThinking: c.Parameters.PreserveThinking,
	}
}

// Preview returns the request the next model call on s would send, with the
// sections it is built from. It assembles the request as a run does, so a run
// started now sends exactly this, with the run's new message, if it has one,
// appended to Messages. Nothing is sent, and the context window bound is not
// applied.
func (a *Agent) Preview(s *Session) (Context, error) {
	if s == nil || s.Conversation == nil {
		return Context{}, errors.New("preview request: session has no conversation")
	}
	return a.assemble(s, a.prompt()), nil
}

// WithMessages returns c with msgs as its messages, prepared as a request
// sends them, and MessageTokens and MessageSizes estimated for them. A
// recorded model call keeps no messages of its own; it is rebuilt with the
// session's path down to the entry its conversation ended at.
func (c Context) WithMessages(msgs []provider.Message) Context {
	c.Messages = make([]provider.Message, 0, len(msgs))
	c.MessageSizes = make([]int, 0, len(msgs))
	c.MessageTokens = 0
	for _, m := range msgs {
		// Metrics belong to session replay, and reasoning goes back to the
		// model only when it is preserved: no provider receives either
		// otherwise, so neither is part of the request.
		m.Metrics = nil
		if !c.Parameters.PreserveThinking {
			m.Reasoning, m.ReasoningItems = "", nil
		}
		if !c.Parameters.ImageInput {
			m = withoutImages(m)
		}
		size := messageTokens(m)
		c.Messages = append(c.Messages, m)
		c.MessageSizes = append(c.MessageSizes, size)
		c.MessageTokens += size
	}
	return c
}

// assemble builds the request for the next model call on s from the system
// prompt sections of the run.
func (a *Agent) assemble(s *Session, prompt []Section) Context {
	return a.sessionBase(s, prompt).WithMessages(s.Conversation.Messages())
}

func (a *Agent) sessionBase(s *Session, prompt []Section) Context {
	c := a.base(prompt)
	c.Sections = append(c.Sections, preambleSections(s.Preamble, s.Memory)...)
	return c
}

// preambleSections lists a stored preamble as sections: its text, and apart
// the memory section it ends with. Their texts joined by a blank line are the
// stored text, so the system prompt is the same bytes either way.
func preambleSections(preamble string, mem MemorySnapshot) []Section {
	if preamble == "" {
		return nil
	}
	if mem.Text == "" || !strings.HasSuffix(preamble, mem.Text) {
		return []Section{newSection(SectionPreamble, preamble)}
	}
	rest := strings.TrimSuffix(strings.TrimSuffix(preamble, mem.Text), "\n\n")
	if rest == "" {
		return []Section{newSection(SectionMemory, mem.Text)}
	}
	return []Section{newSection(SectionPreamble, rest), newSection(SectionMemory, mem.Text)}
}

// base returns the request the run's model calls share, with no messages:
// the system prompt sections, the tool schemas, and the parameters.
func (a *Agent) base(prompt []Section) Context {
	return a.baseWith(prompt, a.registry())
}

// snapshotBase is the request a model call on s would share once snap
// replaced the session's snapshot: its preamble, and its prompt and tools
// where it sets them.
func (a *Agent) snapshotBase(snap Snapshot) Context {
	prompt := a.prompt()
	if snap.Prompt != nil {
		prompt = a.promptWith(snap.Prompt)
	}
	tools := snap.Tools
	if tools == nil {
		tools = a.registry()
	}
	c := a.baseWith(prompt, tools)
	c.Sections = append(c.Sections, preambleSections(snap.Preamble, snap.Memory)...)
	return c
}

// baseWith is base with tools as the tools.
func (a *Agent) baseWith(prompt []Section, tools *tool.Registry) Context {
	c := Context{
		Sections: append([]Section{}, prompt...),
		Tools:    []ToolSchema{},
		Parameters: Parameters{
			Model:            a.opts.Model,
			Sampling:         a.opts.Sampling,
			ThinkingSwitch:   a.opts.ThinkingSwitch,
			PreserveThinking: a.opts.PreserveThinking,
			ImageInput:       a.opts.ImageInput,
		},
	}
	if tools != nil {
		c.Tools = a.toolSchemas(tools)
	}
	return c
}

// toolSchemas lists tools as a request offers them, with their sizes. A model
// call and each prediction around it build the request from the registry, and
// encoding every schema to size it is the same work each time, so it is done
// once per registry. A registry is complete before an agent offers it: a tool
// registered afterwards is not seen by this agent.
func (a *Agent) toolSchemas(tools *tool.Registry) []ToolSchema {
	a.schemaMu.Lock()
	defer a.schemaMu.Unlock()
	schemas, ok := a.schemas[tools]
	if !ok {
		schemas = []ToolSchema{}
		for _, def := range tools.Schemas() {
			schemas = append(schemas, ToolSchema{ToolDef: def, Source: sourceOf(def.Name), Tokens: ToolTokens(def)})
		}
		if a.schemas == nil {
			a.schemas = map[*tool.Registry][]ToolSchema{}
		}
		a.schemas[tools] = schemas
	}
	return slices.Clone(schemas)
}

// ToolTokens estimates the size of one tool definition as JSON, as a
// request sends it. A schema that is not valid JSON cannot be encoded; its
// text is estimated instead.
func ToolTokens(def provider.ToolDef) int {
	data, err := json.Marshal(def)
	if err != nil {
		return EstimateTokens(def.Name + def.Description + string(def.Schema))
	}
	return EstimateTokens(string(data))
}

// messageTokens estimates the size of one message: its JSON without the
// images, and each image at what a model reads it as. The base64 an image
// travels in is no measure of that. Reasoning items repeat the reasoning text
// a message already holds, so they count only when it holds none, as an item
// of a hosted API does with its encrypted content.
func messageTokens(m provider.Message) int {
	images, items := m.Images, m.ReasoningItems
	m.Images, m.ReasoningItems = nil, nil
	tokens := 0
	for _, img := range images {
		tokens += counter.EstimatedImageTokens(img.Width, img.Height)
	}
	if m.Reasoning == "" {
		for _, item := range items {
			tokens += EstimateTokens(string(item))
		}
	}
	data, err := json.Marshal(m)
	if err != nil {
		return tokens + EstimateTokens(m.ModelText()+m.Reasoning)
	}
	return tokens + EstimateTokens(string(data))
}

// withoutImages returns m with its images replaced by a note, which is how a
// model that does not read images is sent a message that carried some: it
// learns there were pictures it cannot see rather than nothing at all.
func withoutImages(m provider.Message) provider.Message {
	if len(m.Images) == 0 {
		return m
	}
	note := "[1 image omitted: the model in use does not accept images]"
	if n := len(m.Images); n > 1 {
		note = fmt.Sprintf("[%d images omitted: the model in use does not accept images]", n)
	}
	m.Images = nil
	if m.Content == "" {
		m.Content = note
	} else {
		m.Content += "\n\n" + note
	}
	return m
}

// Recorder keeps a record of the model calls a run makes, so a client can
// see exactly what each one sent. It is asked about every model call that
// returned a response, however many attempts that took. A call that fails is
// not recorded: the messages only it sent are taken back out of the
// conversation, so nothing stored marks where it ended.
//
// Record is called from another goroutine, in the order of the calls, shortly
// after the call finished; the run does not end before every Record has
// returned.
type Recorder interface {
	Record(ctx context.Context, c ModelCall) error
}

// HeadRecorder is a Recorder that keeps where each call's conversation ended.
// Head is called as the call finishes, in the run's own goroutine: every
// message the call sent is in the Store and its reply is not, so the session's
// newest stored message, the head of its session tree, is the one the call's
// conversation ended at. Its answer is ModelCall.EntryID.
type HeadRecorder interface {
	Recorder
	// Head returns the id of the newest entry stored for the session.
	Head(ctx context.Context, sessionID string) (string, error)
}

// ModelCall is one finished model call, as a Recorder receives it.
type ModelCall struct {
	// EntryID is the session entry the call's conversation ended at, which a
	// HeadRecorder names and any other Recorder leaves empty.
	EntryID string
	// RunID is the turn that made the call: the run_id of its events and of
	// its reply's metrics.
	RunID string
	// SessionID is the session the call was made for.
	SessionID string
	// Context is the request the call sent and the sections it was built
	// from.
	Context Context
	// Usage is what the endpoint measured for this call alone, and zero when
	// it reported nothing.
	Usage provider.Usage
	// Prediction is the size the token counter expected the prompt to be
	// before it was sent, and Drift the prediction less the prompt the
	// endpoint measured, nil when it measured none. An exact prediction with
	// any drift is a bug.
	Prediction provider.Prediction
	Drift      *int
	// Reasoning is how many tokens of the completion were reasoning, and
	// ReasoningSource where that number came from (ReasoningReported or
	// ReasoningTokenised). Both are empty when there is no count.
	Reasoning       provider.Count
	ReasoningSource string
	// ContextWindow is the window the call was judged against, zero when
	// there was none.
	ContextWindow int
	// Queue is what the inference queue did for the call: how long it waited
	// and on which slot. Its Queued is false when the agent has no queue.
	Queue QueueRecord
	// Timings is how long the endpoint took to read the prompt and to
	// generate, as far as anything measured it; the zero value when nothing
	// did.
	Timings provider.Timings
}

// The sources a ModelCall's reasoning count can have.
const (
	// ReasoningReported is the endpoint's own count.
	ReasoningReported = "reported"
	// ReasoningTokenised is a count of the reasoning text by the endpoint's
	// tokenizer, for an endpoint that states none. It approximates what the
	// model generated, so it is never presented as a reported number.
	ReasoningTokenised = "tokenised"
)

// record tells the Recorder about one finished model call. A record is for
// inspection and the conversation it describes is already stored, so a
// failure to keep one is logged and the run goes on. It outlives a run
// cancelled after the response arrived, as the stored messages do.
//
// Only the head of the session is asked for here, because it moves as soon as
// the reply is stored. Counting the reasoning and writing the record, which
// holds the whole request, happen behind the run, one record after another;
// flushRecords waits for them.
func (a *Agent) record(ctx context.Context, s *Session, runID string, c Context, resp response, count counted) {
	if a.opts.Recorder == nil {
		return
	}
	var head string
	if hr, ok := a.opts.Recorder.(HeadRecorder); ok {
		headCtx, cancel := terminal(ctx)
		var err error
		head, err = hr.Head(headCtx, s.ID)
		cancel()
		if err != nil {
			a.opts.Logger.Error("record model call", "session_id", s.ID, "run_id", runID, "error", err)
			return
		}
	}
	call := ModelCall{
		EntryID: head,
		RunID:   runID, SessionID: s.ID, Context: c, Usage: resp.usage,
		Prediction: count.prediction, Drift: count.drift, ContextWindow: a.opts.ContextWindow,
		Queue: resp.queue, Timings: resp.timings,
	}
	a.behindRun(func() {
		recordCtx, cancel := terminal(ctx)
		defer cancel()
		call.Reasoning, call.ReasoningSource = a.reasoningTokens(recordCtx, resp)
		if err := a.opts.Recorder.Record(recordCtx, call); err != nil {
			a.opts.Logger.Error("record model call", "session_id", s.ID, "run_id", runID, "error", err)
		}
	})
}

// behindRun runs job in a goroutine of its own, after every job handed to it
// before.
func (a *Agent) behindRun(job func()) {
	done := make(chan struct{})
	a.recordMu.Lock()
	prev := a.recordTail
	a.recordTail = done
	a.recordMu.Unlock()
	go func() {
		defer close(done)
		if prev != nil {
			<-prev
		}
		job()
	}()
}

// flushRecords waits for the records of the run so far to be written.
func (a *Agent) flushRecords() {
	a.recordMu.Lock()
	tail := a.recordTail
	a.recordMu.Unlock()
	if tail != nil {
		<-tail
	}
}
