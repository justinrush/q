package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/justinrush/q/internal/daemon"
	"github.com/justinrush/q/internal/mission"
	"github.com/justinrush/q/internal/tui"
)

// tuiTemplates converts the configured prompt templates for the board.
func tuiTemplates(in []templateConfig) []tui.PromptTemplate {
	out := make([]tui.PromptTemplate, 0, len(in))
	for _, t := range in {
		out = append(out, tui.PromptTemplate{
			Name: t.Name, Prompt: t.Prompt, Repos: t.Repos, Tool: t.Tool, Model: t.Model, Effort: t.Effort,
		})
	}

	return out
}

// saveTemplates replaces the templates key in the config file. The daemon reads
// templates afresh whenever a watch fires, so it is left running.
func saveTemplates(_ context.Context, templates []tui.PromptTemplate) error {
	path := configPath()
	if path == "" {
		return errors.New("no configuration path is available")
	}

	out := make([]templateConfig, 0, len(templates))
	for _, t := range templates {
		out = append(out, templateConfig{
			Name: t.Name, Prompt: t.Prompt, Repos: t.Repos, Tool: t.Tool, Model: t.Model, Effort: t.Effort,
		})
	}

	if err := writeConfigKey(path, "templates", out); err != nil {
		return err
	}

	cfg.Templates = out

	return nil
}

// loadWatches reads the watches, the templates they start from, and the default
// agent from the config file as it is now, so editing any of them takes effect
// at the next GitLab refresh without restarting the daemon.
func loadWatches() (daemon.WatchConfig, error) {
	s, err := loadConfig(configPath())
	if err != nil {
		return daemon.WatchConfig{}, err
	}

	return watchConfig(s)
}

// watchConfig picks out of settings what the watches need.
func watchConfig(s settings) (daemon.WatchConfig, error) {
	tool := mission.Tool(s.Agents.Default)
	if tool == "" {
		tool = mission.DefaultTool
	}

	if !tool.Valid() {
		return daemon.WatchConfig{}, fmt.Errorf("agents.default %q is not a known agent", s.Agents.Default)
	}

	return daemon.WatchConfig{Watches: s.Watches, Templates: s.Templates, DefaultTool: tool}, nil
}
