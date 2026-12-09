package copilot

import (
	"encoding/json"
	"path/filepath"
	"slices"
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
			want := []string{"--session-id", mission.ShellQuote(inv.SessionID), "--add-dir", mission.ShellQuote(inv.Worktrees[0]), "--model", mission.ShellQuote(inv.Model), "--interactive", mission.PromptArg}
			got := (&Agent{}).Args(inv)
			if !slices.Equal(got, want) {
				t.Fatalf("args = %q, want %q", got, want)
			}
		})
	}
}

func TestModelPicker(t *testing.T) {
	set, err := (Models{"auto", "example", "example"}).Probe(t.Context())
	if err != nil || set.Default != "auto" || len(set.Options) != 2 || set.Options[1].Value != "example" {
		t.Fatalf("catalog = %+v, err = %v", set, err)
	}
}

func TestStatusHooks(t *testing.T) {
	agent := Agent{}
	inv := mission.Invocation{MissionDir: t.TempDir(), QBin: "/Applications/q tools/q"}
	files, err := agent.Artifacts(inv)
	if err != nil || len(files) != 1 || files[0].Path != filepath.Join(inv.MissionDir, ".github", "hooks", "q-status.json") {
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
