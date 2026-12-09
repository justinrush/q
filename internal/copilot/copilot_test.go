package copilot

import (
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
