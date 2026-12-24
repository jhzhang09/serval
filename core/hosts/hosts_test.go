package hosts

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestTarget(t *testing.T) {
	if got := (Host{Address: "a", User: "u", Port: 22}).Target(); got != "u@a" {
		t.Errorf("Target = %q", got)
	}
	if got := (Host{Address: "a", User: "u", Port: 2222}).Target(); got != "u@a:2222" {
		t.Errorf("Target = %q", got)
	}
	if got := (Proxy{Address: "127.0.0.1", Port: 1080}).Target(); got != "socks5://127.0.0.1:1080" {
		t.Errorf("Proxy.Target = %q", got)
	}
	if got := (Proxy{Kind: ProxyHTTP, Address: "::1", Port: 7890, User: "ops", Password: "secret"}).Target(); got != "http://ops@[::1]:7890" {
		t.Errorf("Proxy.Target = %q", got)
	}
}

func TestHostTerminalThemeJSON(t *testing.T) {
	emptyRaw, err := json.Marshal(Host{ID: "h1", Name: "web", Address: "127.0.0.1", Port: 22, User: "ops"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(emptyRaw), "terminalTheme") {
		t.Errorf("empty TerminalTheme should be omitted, got %s", emptyRaw)
	}

	orig := Host{ID: "h2", Name: "prod", Address: "10.0.0.2", Port: 22, User: "ops", Production: true, TerminalTheme: "Dracula"}
	raw, err := json.Marshal(orig)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"terminalTheme":"Dracula"`) {
		t.Errorf("expected terminalTheme field in %s", raw)
	}
	var got Host
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.TerminalTheme != "Dracula" || !got.Production {
		t.Errorf("round-trip mismatch: %+v", got)
	}
}
