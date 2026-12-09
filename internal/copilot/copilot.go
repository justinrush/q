// Package copilot runs missions with GitHub Copilot CLI.
package copilot

import "github.com/justinrush/q/internal/mission"

type Agent struct {
	Binary    string
	ExtraArgs []string
}

func (*Agent) Tool() mission.Tool                                       { return mission.ToolCopilot }
func (a *Agent) Bin() string                                            { return a.Binary }
func (*Agent) Prologue(mission.Invocation) string                       { return "" }
func (*Agent) Artifacts(mission.Invocation) ([]mission.Artifact, error) { return nil, nil }
func (*Agent) HookEvents() []string                                     { return nil }

func (a *Agent) Args(inv mission.Invocation) []string {
	args := mission.ShellQuoteAll(a.ExtraArgs)
	if inv.SessionID != "" {
		args = append(args, "--session-id", mission.ShellQuote(inv.SessionID))
	}
	for _, path := range inv.Worktrees {
		args = append(args, "--add-dir", mission.ShellQuote(path))
	}
	if inv.Model != "" {
		args = append(args, "--model", mission.ShellQuote(inv.Model))
	}
	if inv.Effort != "" {
		args = append(args, "--reasoning-effort", mission.ShellQuote(inv.Effort))
	}
	return append(args, "--interactive", mission.PromptArg)
}
