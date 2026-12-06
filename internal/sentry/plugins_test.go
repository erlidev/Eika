package sentry_test

import (
	"context"
	"encoding/json"
	"slices"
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

// pluginTools is a fixed set of tool settings by plugin/tool, with the known
// destinations by plugin/tool/destination and the grants.
type pluginTools struct {
	tools  map[string]sentry.PluginTool
	known  map[string]bool
	grants map[string][]sentry.Grant
}

func (p *pluginTools) PluginTool(_ context.Context, plugin, tool string) (sentry.PluginTool, bool, error) {
	t, ok := p.tools[plugin+"/"+tool]
	return t, ok, nil
}

func (p *pluginTools) KnownPluginDestination(_ context.Context, plugin, tool, dest string) (bool, error) {
	return p.known[plugin+"/"+tool+"/"+dest], nil
}

func (p *pluginTools) MarkPluginDestination(_ context.Context, plugin, tool, dest, _ string) error {
	p.known[plugin+"/"+tool+"/"+dest] = true
	return nil
}

func (p *pluginTools) PluginGrants(_ context.Context, plugin, tool string) ([]sentry.Grant, error) {
	return p.grants[plugin+"/"+tool], nil
}

func TestPluginCallsFollowTheToolSettingThenKnownDestinationsAndGrants(t *testing.T) {
	tests := []struct {
		name, args, dest string
		want             sentry.Decision
	}{
		{"cal/list", `{}`, "", sentry.Allow},
		{"mail/send", `{"to":"new@example.com"}`, "new@example.com", sentry.Ask},
		{"mail/send", `{"to":"Sent@Example.com"}`, "Sent@Example.com", sentry.Allow},
		{"mail/send", `{"to":"typed@example.com"}`, "typed@example.com", sentry.Allow},
		{"mail/send", `{"to":"paged@example.com"}`, "paged@example.com", sentry.Ask},
		{"cal/delete", `{}`, "", sentry.Ask},
		{"cal/delete", `{"calendar":"work"}`, "", sentry.Allow},
		{"gh/nuke", `{}`, "", sentry.Deny},
		{"cal/unlisted", `{}`, "", sentry.Ask},
		{"cal/list", `{"filter":{"notes":["` + testKey + `"]}}`, "", sentry.Deny},
	}
	for _, tt := range tests {
		t.Run(tt.name+" "+tt.args, func(t *testing.T) {
			tools := &pluginTools{
				tools: map[string]sentry.PluginTool{
					"cal/list":   {Setting: sentry.ToolAllow},
					"mail/send":  {Setting: sentry.ToolKnown, DestinationArg: "to"},
					"cal/delete": {Setting: sentry.ToolAsk},
					"gh/nuke":    {Setting: sentry.ToolBlock},
				},
				known:  map[string]bool{"mail/send/sent@example.com": true},
				grants: map[string][]sentry.Grant{"cal/delete": {{Argument: "calendar", Value: "work"}}},
			}
			dests := newDestLog()
			_ = dests.RecordDestinations(t.Context(), "s", sentry.DestsOf("typed@example.com"), sentry.DestUser, "")
			_ = dests.RecordDestinations(t.Context(), "s", sentry.DestsOf("paged@example.com"), sentry.DestContent, "")
			g := sentry.New(sentry.Options{Audit: &records{}, PluginTools: tools, Destinations: dests})
			v, err := g.Decide(t.Context(), sentry.Action{
				Kind: sentry.KindPlugin, Name: tt.name, Args: json.RawMessage(tt.args),
				Destination: tt.dest, Principal: sentry.Principal{Session: "s"},
			})
			if err != nil {
				t.Fatal(err)
			}
			if v.Decision != tt.want {
				t.Errorf("Decide = %+v, want %s", v, tt.want)
			}
			if tt.dest == "typed@example.com" && !tools.known["mail/send/typed@example.com"] {
				t.Error("a destination the user named did not become known")
			}
		})
	}
}

func TestTheIndexRecordsURLsAddressesAndHostsCanonically(t *testing.T) {
	got := sentry.DestinationsIn("Mail Bob@Example.COM or see HTTPS://user:pw@Docs.Example.org/a?b=1#top and api.example.net.")
	want := []string{
		"https://docs.example.org/a?b=1",
		"docs.example.org",
		"bob@example.com",
		"example.com",
		"api.example.net",
	}
	if !slices.Equal(got, want) {
		t.Errorf("DestinationsIn = %q, want %q", got, want)
	}
	for in, want := range map[string]string{
		"Bob@Example.COM": "bob@example.com",
		"#General":        "#General",
		"owner/repo":      "owner/repo",
		"Example.com.":    "example.com",
	} {
		if got := sentry.CanonicalDestination(in); got != want {
			t.Errorf("CanonicalDestination(%q) = %q, want %q", in, got, want)
		}
	}
}
