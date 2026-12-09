package main

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/justinrush/q/internal/mission"
	"github.com/justinrush/q/internal/tui"
)

func TestSaveTemplatesRoundTrips(t *testing.T) {
	path := filepath.Join(t.TempDir(), "q-config.json")
	if err := os.WriteFile(path, []byte(`{"repos":{"roots":["/dev"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	previousFlag, previousCfg := configFlag, cfg
	t.Cleanup(func() { configFlag, cfg = previousFlag, previousCfg })
	configFlag = path

	want := []tui.PromptTemplate{{
		Name: "review", Prompt: "Review {ref}.\nLine two.", Repos: []string{"/dev/a", "/dev/b"},
		Tool: mission.ToolClaude, Model: "opus", Effort: "high",
	}}
	if err := saveTemplates(context.Background(), want); err != nil {
		t.Fatal(err)
	}

	file, err := readConfigFile(path)
	if err != nil {
		t.Fatal(err)
	}

	var got settings
	applyFile(&got, file)

	if templates := tuiTemplates(got.Templates); !reflect.DeepEqual(templates, want) {
		t.Fatalf("templates = %+v", templates)
	}

	if file.Repos == nil || len(file.Repos.Roots) != 1 {
		t.Fatalf("other config lost: %+v", file.Repos)
	}
}

func TestWatchesAreReadFromTheConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "q-config.json")
	body := `{
  "agents": {"default": "codex"},
  "templates": [{"name": "pqa", "prompt": "Fix {ref}", "tool": "claude", "model": "opus"}],
  "watches": [
    {"name": "respond", "event": "lane", "lane": "respond", "template": "pqa", "operation": "ops"},
    {"name": "asked", "event": "reviewerAdded", "template": "review", "operation": "ops", "brief": true}
  ]
}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	previousFlag := configFlag
	t.Cleanup(func() { configFlag = previousFlag })
	configFlag = path
	t.Setenv(EnvDefaultTool, "")

	got, err := loadWatches()
	if err != nil {
		t.Fatal(err)
	}

	if got.DefaultTool != mission.ToolCodex || len(got.Templates) != 1 || got.Templates[0].Model != "opus" ||
		len(got.Watches) != 2 || got.Watches[0].Lane != "respond" || !got.Watches[1].Brief {
		t.Fatalf("watch config = %+v", got)
	}

	// The file is read again each time, so an edit needs no restart.
	if err := os.WriteFile(path, []byte(`{"watches": []}`), 0o600); err != nil {
		t.Fatal(err)
	}

	if got, err := loadWatches(); err != nil || len(got.Watches) != 0 || got.DefaultTool != mission.DefaultTool {
		t.Fatalf("after edit: %+v %v", got, err)
	}

	// A typo in a watch is caught rather than silently ignored.
	if err := os.WriteFile(path, []byte(`{"watches": [{"name": "x", "evnt": "lane"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := loadWatches(); err == nil {
		t.Fatal("an unknown watch key was accepted")
	}
}
