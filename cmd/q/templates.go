package main

import (
	"context"
	"errors"

	"github.com/justinrush/q/internal/tui"
)

// tuiTemplates converts the configured prompt templates for the board.
func tuiTemplates(in []templateConfig) []tui.PromptTemplate {
	out := make([]tui.PromptTemplate, 0, len(in))
	for _, t := range in {
		out = append(out, tui.PromptTemplate{Name: t.Name, Prompt: t.Prompt, Repos: t.Repos})
	}

	return out
}

// saveTemplates replaces the templates key in the config file. Only the board
// reads templates, so unlike the other settings it edits, the daemon is left
// running.
func saveTemplates(_ context.Context, templates []tui.PromptTemplate) error {
	path := configPath()
	if path == "" {
		return errors.New("no configuration path is available")
	}

	out := make([]templateConfig, 0, len(templates))
	for _, t := range templates {
		out = append(out, templateConfig{Name: t.Name, Prompt: t.Prompt, Repos: t.Repos})
	}

	if err := writeConfigKey(path, "templates", out); err != nil {
		return err
	}

	cfg.Templates = out

	return nil
}
