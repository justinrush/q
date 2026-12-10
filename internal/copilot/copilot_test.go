package copilot

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/justinrush/q/internal/mission"
)

func TestSessionArgs(t *testing.T) {
	for name, tc := range map[string]struct{ resume bool }{
		"new session":         {},
		"resume same session": {resume: true},
	} {
		t.Run(name, func(t *testing.T) {
			inv := mission.Invocation{SessionID: "mission-uuid", Resume: tc.resume, Worktrees: []string{"/tmp/review tree"}, Model: "auto"}
			want := []string{"--assisted-approval", "--session-id", mission.ShellQuote(inv.SessionID), "--add-dir", mission.ShellQuote(inv.Worktrees[0]), "--model", mission.ShellQuote(inv.Model), "--interactive", mission.PromptArg}
			got := (&Agent{}).Args(inv)
			if !slices.Equal(got, want) {
				t.Fatalf("args = %q, want %q", got, want)
			}
		})
	}
}

func TestModelPicker(t *testing.T) {
	set := modelSet(nil, []string{"auto", "example", "example"}, nil)
	if set.Default != "auto" || len(set.Options) != 2 || set.Options[1].Value != "example" {
		t.Fatalf("catalog = %+v", set)
	}
}

func TestStatusHooks(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.json")
	agent := Agent{ConfigPath: configPath}
	inv := mission.Invocation{MissionDir: t.TempDir(), QBin: "/Applications/q tools/q"}
	files, err := agent.Artifacts(inv)
	if err != nil || len(files) != 2 || files[0].Path != filepath.Join(inv.MissionDir, ".github", "hooks", "q-status.json") || files[1].Path != configPath {
		t.Fatalf("artifacts = %+v, err = %v", files, err)
	}
	var file struct {
		Version int
		Hooks   map[string][]hookCommand
	}
	err = json.Unmarshal(files[0].Data, &file)
	if err != nil || file.Version != 1 {
		t.Fatalf("hook file = %s, err = %v", files[0].Data, err)
	}
	for _, event := range agent.HookEvents() {
		hooks := file.Hooks[event]
		want := mission.HookCommand(mission.ShellQuote(inv.QBin), mission.ToolCopilot, event)
		if len(hooks) != 1 || hooks[0].Bash != want {
			t.Errorf("%s hooks = %+v", event, hooks)
		}
	}
	ev, err := mission.ParseToolHookEventBytes(agent.Tool(), []byte(`{"sessionId":"s","toolName":"bash","agent_id":"child"}`), mission.EventPermissionRequest)
	if err != nil || ev.SessionID != "s" || ev.ToolName != "bash" || ev.AgentID != "child" {
		t.Fatalf("permission event = %+v, err = %v", ev, err)
	}
}

func TestTrustFoldersMerge(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.json")
	agent := Agent{ConfigPath: configPath}
	inv := mission.Invocation{
		MissionDir:  "/missions/live-a",
		MissionDirs: []string{"/missions/live-a", "/missions/live-b"},
		Worktrees:   []string{"/missions/live-a/repo"},
		QBin:        "/usr/local/bin/q",
	}

	files, err := agent.Artifacts(inv)
	if err != nil {
		t.Fatalf("Artifacts() error = %v", err)
	}
	cfg := files[1]

	existing := []byte("// User settings belong in settings.json.\n// This file is managed automatically.\n{\n  \"firstLaunchAt\": \"2026-09-09T17:35:46.929Z\",\n  \"trustedFolders\": [\n    \"/Users/me/code\",\n    \"/missions/deleted-old\"\n  ]\n}\n")
	merged, changed := cfg.Merge(cfg.Data, existing)
	if !changed {
		t.Fatal("Merge() changed = false, want true")
	}
	if !strings.HasPrefix(string(merged), "// User settings belong in settings.json.\n// This file is managed automatically.\n") {
		t.Fatalf("leading comments not preserved:\n%s", merged)
	}

	_, body := splitLeadingComments(merged)
	var doc struct {
		FirstLaunchAt  string   `json:"firstLaunchAt"`
		TrustedFolders []string `json:"trustedFolders"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatalf("merged JSON invalid: %v\n%s", err, merged)
	}
	if doc.FirstLaunchAt != "2026-09-09T17:35:46.929Z" {
		t.Fatalf("firstLaunchAt = %q", doc.FirstLaunchAt)
	}
	want := []string{"/Users/me/code", "/missions/live-a", "/missions/live-a/repo", "/missions/live-b"}
	if !slices.Equal(doc.TrustedFolders, want) {
		t.Fatalf("trustedFolders = %q, want %q", doc.TrustedFolders, want)
	}

	// Second merge with identical targets should be a no-op.
	if _, changed := cfg.Merge(cfg.Data, merged); changed {
		t.Fatal("second Merge() changed = true, want false")
	}

	// Malformed JSON must be left untouched.
	if out, changed := cfg.Merge(cfg.Data, []byte("{not-json")); changed || string(out) != "{not-json" {
		t.Fatalf("malformed Merge() = %q, %v", out, changed)
	}
}
