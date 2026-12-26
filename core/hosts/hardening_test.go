package hosts

import "testing"

func TestRouteAndWorkspaceHardening(t *testing.T) {
	for _, bad := range []string{"host:22:33", "user@bad\nhost:22", "bad host:22"} {
		if _, _, _, err := ParseJumpSpec(bad); err == nil {
			t.Errorf("ParseJumpSpec(%q) should fail", bad)
		}
	}
	all := []Host{
		{ID: "1", Name: "dup", Address: "10.0.0.1", Port: 22},
		{ID: "2", Name: "dup", Address: "10.0.0.2", Port: 22},
		{ID: "3", Name: "tel", Address: "10.0.0.3", Port: 23, Protocol: ProtocolTelnet},
	}
	if _, err := ResolveRoute(Host{ID: "t", ProxyJump: "dup"}, all, "u"); err == nil {
		t.Fatal("ResolveRoute should reject ambiguous duplicate jump name")
	}
	if _, err := ResolveRoute(Host{ID: "t", ProxyJump: "tel"}, all, "u"); err == nil {
		t.Fatal("ResolveRoute should reject telnet host as jump")
	}
	deep := &WorkspacePane{}
	for range 10 {
		deep = &WorkspacePane{First: deep, Second: &WorkspacePane{}}
	}
	ws := Workspace{Name: "w", Tabs: []WorkspaceTab{{Local: true, Root: deep}}}
	if err := ws.Validate(); err == nil {
		t.Fatal("Workspace.Validate should reject deeply nested pane tree")
	}
}
