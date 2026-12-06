package sentry_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/erlidev/eika/internal/sentry"
)

func TestProposeToolFollowsTheAnnotationsAndSchema(t *testing.T) {
	yes, no := true, false
	mail := json.RawMessage(`{"type":"object","properties":{"To":{"type":"string"},"body":{"type":"string"}}}`)
	plain := json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"}}}`)
	tests := []struct {
		name    string
		hints   sentry.ToolHints
		setting sentry.ToolSetting
		dest    string
	}{
		{"read only", sentry.ToolHints{ReadOnly: &yes, Schema: plain}, sentry.ToolAllow, ""},
		{"destructive wins over read only", sentry.ToolHints{ReadOnly: &yes, Destructive: &yes, Schema: mail}, sentry.ToolAsk, "To"},
		{"destination", sentry.ToolHints{Schema: mail}, sentry.ToolKnown, "To"},
		{"closed world", sentry.ToolHints{OpenWorld: &no, Schema: plain}, sentry.ToolAllow, ""},
		{"no hints", sentry.ToolHints{Schema: plain}, sentry.ToolAsk, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := sentry.ProposeTool(tt.hints)
			if got.Setting != tt.setting || got.DestinationArg != tt.dest {
				t.Errorf("ProposeTool = %+v, want %s with destination %q", got, tt.setting, tt.dest)
			}
		})
	}
}

// pluginTools is a fixed set of tool settings, by plugin/tool.
type pluginTools map[string]sentry.PluginTool

func (p pluginTools) PluginTool(_ context.Context, plugin, tool string) (sentry.PluginTool, bool, error) {
	t, ok := p[plugin+"/"+tool]
	return t, ok, nil
}

func TestPluginCallsFollowTheToolSetting(t *testing.T) {
	tools := pluginTools{
		"cal/list":   {Setting: sentry.ToolAllow},
		"mail/send":  {Setting: sentry.ToolKnown, DestinationArg: "to"},
		"cal/delete": {Setting: sentry.ToolAsk},
		"gh/nuke":    {Setting: sentry.ToolBlock},
	}
	tests := []struct {
		name, args string
		want       sentry.Decision
	}{
		{"cal/list", `{}`, sentry.Allow},
		{"mail/send", `{"to":"a@example.com"}`, sentry.Ask},
		{"cal/delete", `{}`, sentry.Ask},
		{"gh/nuke", `{}`, sentry.Deny},
		{"cal/unlisted", `{}`, sentry.Ask},
		{"cal/list", `{"filter":{"notes":["` + testKey + `"]}}`, sentry.Deny},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := sentry.New(sentry.Options{Audit: &records{}, PluginTools: tools})
			v, err := g.Decide(t.Context(), sentry.Action{Kind: sentry.KindPlugin, Name: tt.name, Args: json.RawMessage(tt.args)})
			if err != nil {
				t.Fatal(err)
			}
			if v.Decision != tt.want {
				t.Errorf("Decide = %+v, want %s", v, tt.want)
			}
		})
	}
}
