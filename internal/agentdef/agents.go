package agentdef

import (
	"embed"
	"fmt"
	"strings"

	"github.com/erlidev/eika/internal/agent"
)

//go:embed prompts/*.md
var prompts embed.FS

// Compaction holds the built-in instructions for summary calls.
type Compaction struct {
	Summary    string `json:"summary"`
	Update     string `json:"update"`
	TurnPrefix string `json:"turn_prefix"`
}

// Definition is one built-in agent with its fixed capabilities.
type Definition struct {
	Name        string     `json:"name"`
	Description string     `json:"description"`
	Class       string     `json:"class"`
	Prompt      string     `json:"prompt"`
	Tools       []string   `json:"tools"`
	MaxTurns    int        `json:"max_turns"`
	Compaction  Compaction `json:"compaction"`
}

// Override contains the fields the user can replace. Nil uses the built-in.
type Override struct {
	Class  *string `json:"class"`
	Prompt *string `json:"prompt"`
}

// Validate rejects unsupported classes, NUL bytes and prompts larger than 64 KiB.
func (o Override) Validate() error {
	if o.Class != nil && *o.Class != "main" && *o.Class != "fast" && *o.Class != "deep" {
		return fmt.Errorf("class must be main, fast or deep")
	}
	if o.Prompt != nil && len(*o.Prompt) > 64<<10 {
		return fmt.Errorf("prompt must be at most 65536 bytes")
	}
	if o.Prompt != nil && strings.ContainsRune(*o.Prompt, '\x00') {
		return fmt.Errorf("prompt must not contain NUL")
	}
	return nil
}

// Apply returns d with the user's class and prompt where set.
func (o Override) Apply(d Definition) Definition {
	if o.Class != nil {
		d.Class = *o.Class
	}
	if o.Prompt != nil {
		d.Prompt = *o.Prompt
	}
	return d
}

// Builtins returns all definitions in stable name order.
func Builtins() []Definition {
	return []Definition{
		definition("eika", "Converses, plans and delegates work.", "main", 40, []string{"history_read", "history_search", "memory_forget", "memory_read", "memory_search", "memory_write", "plugin_call", "plugin_find", "project_create", "project_list", "project_open", "project_update",
			"routine_create", "routine_delete", "routine_list", "routine_update", "skill_use", "subagent_cancel", "subagent_message", "subagent_start", "subagent_status", "wake_me", "web_search"}, ownCompaction("eika")),
		definition("researcher", "Reads the web and reports findings.", "fast", 200, []string{"ask_user", "report", "routine_create", "routine_delete", "routine_list", "routine_update", "wake_me", "web_fetch", "web_search"},
			preserving("Preserve the research question, findings, source URLs, uncertainty and open questions.")),
		definition("worker", "Does work on a computer and reports results.", "main", 200, []string{"ask_user", "bash", "file_edit", "file_read", "file_write", "report", "routine_create", "routine_delete", "routine_list", "routine_update", "skill_use", "wake_me", "web_fetch", "web_search"},
			preserving("Preserve the brief, changed files, commands, checks, errors and remaining work.")),
	}
}

// Lookup returns the named built-in, or false for an unknown name.
func Lookup(name string) (Definition, bool) {
	for _, d := range Builtins() {
		if d.Name == name {
			return d, true
		}
	}
	return Definition{}, false
}

// prompt returns an embedded prompt file.
func prompt(name string) string {
	// All paths are compile-time assets covered by the definition tests.
	b, _ := prompts.ReadFile("prompts/" + name + ".md")
	return string(b)
}

func definition(name, description, class string, turns int, tools []string, compaction Compaction) Definition {
	return Definition{Name: name, Description: description, Class: class, MaxTurns: turns, Tools: tools,
		Prompt: prompt(name), Compaction: compaction}
}

// ownCompaction returns the compaction prompts an agent has files of its own
// for.
func ownCompaction(name string) Compaction {
	return Compaction{Summary: prompt(name + "-summary"), Update: prompt(name + "-update"), TurnPrefix: prompt(name + "-turn-prefix")}
}

// preserving returns the built-in compaction prompts with one closing line
// that names what the agent's summaries must keep.
func preserving(line string) Compaction {
	tail := "\n\n" + line + "\n"
	return Compaction{Summary: agent.SummaryPrompt + tail, Update: agent.UpdatePrompt + tail, TurnPrefix: agent.TurnPrefixPrompt + tail}
}
