package copilot

import (
	"encoding/json"
	"path/filepath"

	"github.com/justinrush/q/internal/mission"
)

func (*Agent) HookEvents() []string {
	return []string{mission.EventSessionStart, mission.EventUserPromptSubmit, mission.EventPreToolUse, mission.EventPermissionRequest, mission.EventPostToolUse, mission.EventStop, mission.EventSessionEnd}
}

type hookCommand struct {
	Type    string `json:"type"`
	Bash    string `json:"bash"`
	Timeout int    `json:"timeoutSec"`
}

func (a *Agent) Artifacts(inv mission.Invocation) ([]mission.Artifact, error) {
	hooks := make(map[string][]hookCommand)
	for _, event := range a.HookEvents() {
		command := mission.HookCommand(mission.ShellQuote(inv.QBin), a.Tool(), event)
		hooks[event] = []hookCommand{{Type: "command", Bash: command, Timeout: mission.HookTimeoutSeconds}}
	}
	file := struct {
		Version int                      `json:"version"`
		Hooks   map[string][]hookCommand `json:"hooks"`
	}{1, hooks}
	data, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return nil, err
	}
	path := filepath.Join(inv.MissionDir, ".github", "hooks", "q-status.json")
	hooksArtifact := mission.Artifact{Path: path, Data: append(data, '\n')}

	configArtifact, err := a.trustArtifact(inv)
	if err != nil {
		return nil, err
	}

	return []mission.Artifact{hooksArtifact, configArtifact}, nil
}
