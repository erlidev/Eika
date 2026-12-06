//go:build docker

package store_test

import (
	"testing"

	"github.com/erlidev/eika/internal/sentry"
	"github.com/erlidev/eika/internal/store"
	"github.com/erlidev/eika/internal/store/storetest"
)

func TestDestinationIndexKeepsFirstSourceUserWinsAndIsInherited(t *testing.T) {
	ctx := t.Context()
	st := storetest.Open(t)
	var _ sentry.DestinationLog = (*store.Store)(nil)

	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(st.RecordDestinations(ctx, "s1", sentry.DestsOf("a.example", "b.example", "a.example"), sentry.DestContent, "web:p.example"))
	must(st.RecordDestinations(ctx, "s1", sentry.DestsOf("a.example"), sentry.DestSearch, "web:q.example"))
	must(st.RecordDestinations(ctx, "s1", sentry.DestsOf("b.example"), sentry.DestUser, "user"))
	must(st.RecordDestinations(ctx, "s1", sentry.DestsOf("b.example"), sentry.DestContent, "web:p.example"))
	must(st.InheritDestinations(ctx, "s1", "child"))
	must(st.RecordDestinations(ctx, "s1", sentry.DestsOf("c.example"), sentry.DestSearch, "web:q.example"))

	for _, tc := range []struct {
		session, host string
		want          sentry.DestSource
		found         bool
	}{
		{"s1", "a.example", sentry.DestContent, true},
		{"s1", "b.example", sentry.DestUser, true},
		{"child", "b.example", sentry.DestUser, true},
		{"child", "c.example", "", false},
	} {
		got, ok, err := st.DestinationSource(ctx, tc.session, tc.host)
		if err != nil || ok != tc.found || got != tc.want {
			t.Errorf("%s %s = %q, %v, %v; want %q, %v", tc.session, tc.host, got, ok, err, tc.want, tc.found)
		}
	}

	must(st.MarkKnown(ctx, "", "fine.example", "fine"))
	must(st.MarkKnown(ctx, "c1", "reached.example", "reached"))
	for _, tc := range []struct {
		computer, host string
		want           bool
	}{
		{"c2", "fine.example", true},
		{"c1", "reached.example", true},
		{"c2", "reached.example", false},
	} {
		if got, err := st.KnownHost(ctx, tc.computer, tc.host); err != nil || got != tc.want {
			t.Errorf("known %s on %s = %v, %v; want %v", tc.host, tc.computer, got, err, tc.want)
		}
	}

	// A content record keeps its wrapper and score; the user's record of the
	// same value replaces it.
	score := 0.8
	must(st.RecordDestinations(ctx, "s1", []sentry.Dest{{Value: "bob@example.com", ContentID: "c1", Score: &score}}, sentry.DestContent, "plugin:mail/list"))
	if got, _, err := st.DestinationSource(ctx, "s1", "bob@example.com"); err != nil || got != sentry.DestContent {
		t.Errorf("content address = %q, %v", got, err)
	}

	// Known destinations and grants belong to a plugin and go with it.
	mail, err := st.CreateMCPServer(ctx, store.MCPServer{Name: "mail", Kind: "http", URL: "https://mail.example/mcp"})
	must(err)
	must(st.MarkPluginDestination(ctx, "mail", "send", "bob@example.com", ""))
	must(st.AddPluginGrant(ctx, "mail", "send", sentry.Grant{Argument: "from", Value: "work"}, "ap1"))
	if known, err := st.KnownPluginDestination(ctx, "mail", "send", "bob@example.com"); err != nil || !known {
		t.Errorf("known destination = %v, %v", known, err)
	}
	if grants, err := st.PluginGrants(ctx, "mail", "send"); err != nil || len(grants) != 1 || grants[0].Value != "work" {
		t.Errorf("grants = %v, %v", grants, err)
	}
	must(st.DeleteMCPServer(ctx, mail.ID))
	if _, err := st.CreateMCPServer(ctx, store.MCPServer{Name: "mail", Kind: "http", URL: "https://other.example/mcp"}); err != nil {
		t.Fatal(err)
	}
	if known, err := st.KnownPluginDestination(ctx, "mail", "send", "bob@example.com"); err != nil || known {
		t.Errorf("a new plugin with the old name inherited a known destination: %v, %v", known, err)
	}
}
