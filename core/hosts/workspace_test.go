package hosts

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
)

func TestWorkspacePanePresetsAndKind(t *testing.T) {
	cases := []struct {
		preset     string
		wantLeaves int
		wantKind   string
	}{
		{"", 1, PresetSingle},
		{PresetSingle, 1, PresetSingle},
		{PresetHSplit, 2, PresetHSplit},
		{PresetVSplit, 2, PresetVSplit},
		{PresetGrid2x2, 4, PresetGrid2x2},
	}
	for _, tc := range cases {
		p := WorkspacePanePreset(tc.preset)
		if got := p.Leaves(); got != tc.wantLeaves {
			t.Fatalf("preset %q Leaves() = %d, want %d", tc.preset, got, tc.wantLeaves)
		}
		if got := WorkspacePanePresetKind(p); got != tc.wantKind {
			t.Fatalf("preset %q WorkspacePanePresetKind() = %q, want %q", tc.preset, got, tc.wantKind)
		}
	}

	var nilPane *WorkspacePane
	if nilPane.Leaves() != 1 || WorkspacePanePresetKind(nilPane) != PresetSingle {
		t.Fatal("nil pane should be treated as single leaf")
	}
	if nilPane.Clone() != nil {
		t.Fatal("nil pane Clone() should return nil")
	}

	custom := &WorkspacePane{
		Vertical: false,
		Percent:  35,
		First:    &WorkspacePane{},
		Second:   &WorkspacePane{},
	}
	if got := WorkspacePanePresetKind(custom); got != PresetCustom {
		t.Fatalf("non-50%% split should be PresetCustom, got %q", got)
	}
	if got := WorkspacePanePresetKind(&WorkspacePane{First: &WorkspacePane{}, Second: WorkspacePanePreset(PresetHSplit)}); got != PresetCustom {
		t.Fatalf("asymmetric tree should be PresetCustom, got %q", got)
	}
}

func TestWorkspaceCloneTotalPanesHostIDsAndValidate(t *testing.T) {
	orig := Workspace{
		ID:          "ws-1",
		Name:        "生产值班",
		Description: "网关 + 监控",
		AutoMonitor: true,
		Active:      1,
		Tabs: []WorkspaceTab{
			{HostID: "h1", Root: WorkspacePanePreset(PresetHSplit)},
			{Local: true, Root: WorkspacePanePreset(PresetSingle)},
			{HostID: "h2", Root: WorkspacePanePreset(PresetGrid2x2)},
			{HostID: "h1", Root: WorkspacePanePreset(PresetVSplit)},
		},
	}

	if err := orig.Validate(); err != nil {
		t.Fatalf("expected valid workspace, got %v", err)
	}
	if got := orig.TotalPanes(); got != 9 {
		t.Fatalf("TotalPanes() = %d, want 9", got)
	}
	wantIDs := []string{"h1", "h2"}
	if got := orig.HostIDs(); !reflect.DeepEqual(got, wantIDs) {
		t.Fatalf("HostIDs() = %v, want %v", got, wantIDs)
	}

	cp := orig.Clone()
	cp.Tabs[0].HostID = "mutated"
	cp.Tabs[0].Root.Percent = 70
	if orig.Tabs[0].HostID != "h1" || orig.Tabs[0].Root.Percent != 50 {
		t.Fatalf("Clone() did not isolate nested mutations: orig=%+v root=%+v", orig.Tabs[0], orig.Tabs[0].Root)
	}

	// Validate error cases
	if err := (Workspace{Tabs: orig.Tabs}).Validate(); !errors.Is(err, ErrWorkspaceNameEmpty) {
		t.Fatalf("expected ErrWorkspaceNameEmpty, got %v", err)
	}
	if err := (Workspace{Name: "   ", Tabs: orig.Tabs}).Validate(); !errors.Is(err, ErrWorkspaceNameEmpty) {
		t.Fatalf("expected ErrWorkspaceNameEmpty for whitespace name, got %v", err)
	}
	if err := (Workspace{Name: "empty"}).Validate(); !errors.Is(err, ErrWorkspaceTabsEmpty) {
		t.Fatalf("expected ErrWorkspaceTabsEmpty, got %v", err)
	}
	if err := (Workspace{Name: "bad", Tabs: []WorkspaceTab{{HostID: " "}}}).Validate(); !errors.Is(err, ErrWorkspaceInvalidTab) {
		t.Fatalf("expected ErrWorkspaceInvalidTab, got %v", err)
	}

	// JSON round-trip
	raw, err := json.Marshal(orig)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	var decoded Workspace
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	if !reflect.DeepEqual(decoded, orig) {
		t.Fatalf("JSON round-trip mismatch:\ngot:  %+v\nwant: %+v", decoded, orig)
	}
}
