package copilot

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/justinrush/q/internal/mission"
)

func (a *Agent) resolveConfigPath() (string, error) {
	if a.ConfigPath != "" {
		return a.ConfigPath, nil
	}
	if env := strings.TrimSpace(os.Getenv("COPILOT_HOME")); env != "" {
		return filepath.Join(env, "config.json"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("locating the home directory: %w", err)
	}
	return filepath.Join(home, ".copilot", "config.json"), nil
}

// trustArtifact pre-trusts mission directories in Copilot CLI's config.json so
// launching a mission does not stop on an interactive folder-trust prompt.
func (a *Agent) trustArtifact(inv mission.Invocation) (mission.Artifact, error) {
	configPath, err := a.resolveConfigPath()
	if err != nil {
		return mission.Artifact{}, err
	}

	generated, err := renderConfig(inv)
	if err != nil {
		return mission.Artifact{}, fmt.Errorf("rendering copilot config: %w", err)
	}

	return mission.Artifact{
		Path: configPath,
		Data: generated,
		Merge: func(generated, existing []byte) ([]byte, bool) {
			return mergeConfig(inv, generated, existing)
		},
	}, nil
}

func targetFolders(inv mission.Invocation) []string {
	var list []string
	seen := map[string]bool{}
	add := func(p string) {
		if p != "" && !seen[p] {
			seen[p] = true
			list = append(list, p)
		}
	}
	if inv.MissionDir != "" {
		add(inv.MissionDir)
	}
	for _, d := range inv.MissionDirs {
		add(d)
	}
	for _, w := range inv.Worktrees {
		add(w)
	}
	slices.Sort(list)
	return list
}

func renderConfig(inv mission.Invocation) ([]byte, error) {
	doc := map[string]any{
		"trustedFolders": targetFolders(inv),
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// splitLeadingComments separates any leading JSONC // comment lines (which
// Copilot CLI writes at the top of config.json) from the JSON document body.
func splitLeadingComments(data []byte) (prefix, body []byte) {
	offset := 0
	for offset < len(data) {
		nl := bytes.IndexByte(data[offset:], '\n')
		var line []byte
		next := len(data)
		if nl >= 0 {
			line = data[offset : offset+nl]
			next = offset + nl + 1
		} else {
			line = data[offset:]
		}
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 || bytes.HasPrefix(trimmed, []byte("//")) {
			offset = next
			continue
		}
		break
	}
	return data[:offset], data[offset:]
}

func mergeConfig(inv mission.Invocation, generated, existing []byte) ([]byte, bool) {
	if len(existing) == 0 {
		return generated, true
	}

	prefix, body := splitLeadingComments(existing)
	keyOrder, root, ok := decodeOrderedObject(body)
	if !ok {
		return existing, false
	}

	var existingFolders []string
	hasTrustedFolders := false
	if raw, exists := root["trustedFolders"]; exists {
		hasTrustedFolders = true
		_ = json.Unmarshal(raw, &existingFolders)
	}

	finalFolders := mergeTrustedFolders(inv, existingFolders)
	if hasTrustedFolders && slices.Equal(existingFolders, finalFolders) {
		return existing, false
	}

	rawFolders, err := json.Marshal(finalFolders)
	if err != nil {
		return existing, false
	}
	root["trustedFolders"] = rawFolders
	if !hasTrustedFolders {
		keyOrder = append(keyOrder, "trustedFolders")
	}

	out, ok := encodeOrderedObject(prefix, keyOrder, root)
	if !ok {
		return existing, false
	}
	return out, true
}

func decodeOrderedObject(body []byte) ([]string, map[string]json.RawMessage, bool) {
	dec := json.NewDecoder(bytes.NewReader(body))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return nil, nil, false
	}

	var keyOrder []string
	root := map[string]json.RawMessage{}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, nil, false
		}
		key, ok := tok.(string)
		if !ok {
			return nil, nil, false
		}
		keyOrder = append(keyOrder, key)
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, nil, false
		}
		root[key] = raw
	}
	return keyOrder, root, true
}

func mergeTrustedFolders(inv mission.Invocation, existingFolders []string) []string {
	targets := targetFolders(inv)
	liveSet := make(map[string]bool, len(targets))
	for _, d := range targets {
		liveSet[d] = true
	}

	var finalFolders []string
	seen := map[string]bool{}
	for _, p := range existingFolders {
		if isMissionPath(inv.MissionDir, p) && !matchesLiveFolder(p, liveSet) {
			continue
		}
		if !seen[p] {
			seen[p] = true
			finalFolders = append(finalFolders, p)
		}
	}
	for _, d := range targets {
		if !seen[d] {
			seen[d] = true
			finalFolders = append(finalFolders, d)
		}
	}
	return finalFolders
}

func isMissionPath(missionDir, candidate string) bool {
	if missionDir == "" {
		return false
	}
	base := filepath.Dir(missionDir)
	if base == "" || base == "/" || base == "." {
		return false
	}
	rel, err := filepath.Rel(base, candidate)
	if err != nil {
		return false
	}
	return rel != "." && !strings.HasPrefix(rel, "..")
}

func matchesLiveFolder(candidate string, liveSet map[string]bool) bool {
	for live := range liveSet {
		if candidate == live || strings.HasPrefix(candidate, live+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func encodeOrderedObject(prefix []byte, keyOrder []string, root map[string]json.RawMessage) ([]byte, bool) {
	var b bytes.Buffer
	b.Write(prefix)
	b.WriteString("{\n")
	for i, key := range keyOrder {
		var indented bytes.Buffer
		if err := json.Indent(&indented, root[key], "  ", "  "); err != nil {
			return nil, false
		}
		keyJSON, err := json.Marshal(key)
		if err != nil {
			return nil, false
		}
		b.WriteString("  ")
		b.Write(keyJSON)
		b.WriteString(": ")
		b.Write(indented.Bytes())
		if i < len(keyOrder)-1 {
			b.WriteByte(',')
		}
		b.WriteByte('\n')
	}
	b.WriteString("}\n")
	return b.Bytes(), true
}
