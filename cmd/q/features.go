package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/justinrush/q/internal/paths"
	"github.com/justinrush/q/internal/tui"
	"github.com/spf13/cobra"
)

// saveFeatureFlags edits only the feature flag section of the active config.
func saveFeatureFlags(ctx context.Context, features tui.Features) error {
	path := configPath()
	if path == "" {
		return fmt.Errorf("no configuration path is available")
	}
	flags := featureFlagsConfig{
		Memory:         features.Memory,
		NestedMissions: features.NestedMissions,
		DebriefPanes:   features.DebriefPanes,
	}
	if err := writeFeatureFlags(path, flags); err != nil {
		return err
	}
	cfg.Features.Memory = features.Memory
	cfg.Features.NestedMissions = features.NestedMissions
	cfg.Features.DebriefPanes = features.DebriefPanes
	command := &cobra.Command{}
	command.SetContext(ctx)
	if err := restartDaemon(command); err != nil {
		return fmt.Errorf("flags were saved, but daemon restart failed: %w", err)
	}
	return nil
}

func writeFeatureFlags(path string, flags featureFlagsConfig) error {
	return editConfigRoot(path, func(root map[string]json.RawMessage) error {
		encoded, err := json.Marshal(flags)
		if err != nil {
			return err
		}

		root["featureFlags"] = encoded
		delete(root, "memory")

		return nil
	})
}

// editConfigRoot reads the config file as raw top-level keys, lets edit change
// them, and writes the result back atomically. Keys edit does not touch are
// written back byte for byte, so a hand-edited file keeps its other sections.
func editConfigRoot(path string, edit func(map[string]json.RawMessage) error) error {
	root := map[string]json.RawMessage{}

	data, err := os.ReadFile(path) // #nosec G304 -- the user's own config.
	if err != nil && !os.IsNotExist(err) {
		return err
	}

	if len(data) != 0 {
		if err := json.Unmarshal(data, &root); err != nil {
			return err
		}
	}

	if err := edit(root); err != nil {
		return err
	}

	data, err = json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}

	if err := os.MkdirAll(filepath.Dir(path), paths.DirMode); err != nil {
		return err
	}

	temp, err := os.CreateTemp(filepath.Dir(path), ".q-config-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())

	if err := temp.Chmod(paths.FileMode); err != nil {
		temp.Close()
		return err
	}

	if _, err := temp.Write(append(data, '\n')); err != nil {
		temp.Close()
		return err
	}

	if err := temp.Close(); err != nil {
		return err
	}

	return os.Rename(temp.Name(), path)
}
