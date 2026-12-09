package main

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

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

	want := []tui.PromptTemplate{{Name: "review", Prompt: "Review {ref}.\nLine two.", Repos: []string{"/dev/a", "/dev/b"}}}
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
