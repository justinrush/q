package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/justinrush/q/internal/gitlab"
)

func TestLoadConfigReadsGitLabInstances(t *testing.T) {
	path := filepath.Join(t.TempDir(), "q.json")
	body := `{"gitlab": {"instances": [
		{"name": "work", "url": "https://gl.example.com", "refresh": "2m", "tokenEnv": "GL_TOKEN"},
		{"name": "oss", "url": "gitlab.com"},
		{"name": "", "url": "https://nameless"}
	]}}`

	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	s, err := loadConfig(path)
	if err != nil {
		t.Fatal(err)
	}

	got := s.GitLab.Instances
	if len(got) != 2 {
		t.Fatalf("instances = %+v", got)
	}

	if got[0].Refresh != 2*time.Minute || got[0].TokenEnv != "GL_TOKEN" {
		t.Fatalf("work = %+v", got[0])
	}

	if got[1].Refresh != gitlab.DefaultRefresh {
		t.Fatalf("oss refresh = %v, want the default", got[1].Refresh)
	}
}

func TestWriteGitLabKeepsOtherKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "q.json")
	if err := os.WriteFile(path, []byte(`{"logLevel": "debug", "git": {"branchPrefix": "me"}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	instances := upsertGitLabInstance(nil, gitlab.Instance{Name: "work", URL: "https://a", Refresh: time.Minute})
	instances = upsertGitLabInstance(instances, gitlab.Instance{Name: "oss", URL: "https://b"})
	instances = upsertGitLabInstance(instances, gitlab.Instance{Name: "work", URL: "https://c", Refresh: 10 * time.Minute})

	if err := writeConfigKey(path, "gitlab", gitlabFile(instances)); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	var root map[string]json.RawMessage
	if err := json.Unmarshal(data, &root); err != nil {
		t.Fatal(err)
	}

	if string(root["logLevel"]) != `"debug"` || root["git"] == nil {
		t.Fatalf("other keys lost: %s", data)
	}

	s, err := loadConfig(path)
	if err != nil {
		t.Fatal(err)
	}

	got := s.GitLab.Instances
	if len(got) != 2 || got[0].Name != "work" || got[0].URL != "https://c" || got[0].Refresh != 10*time.Minute || got[1].Name != "oss" {
		t.Fatalf("instances = %+v", got)
	}
}

func TestValidateGitLabInstance(t *testing.T) {
	if err := validateGitLabInstance(gitlab.Instance{Name: "w", URL: "gl.example.com"}); err != nil {
		t.Fatalf("bare host rejected: %v", err)
	}

	if err := validateGitLabInstance(gitlab.Instance{URL: "https://gl"}); err == nil {
		t.Fatal("nameless instance accepted")
	}

	if err := validateGitLabInstance(gitlab.Instance{Name: "w", URL: ""}); err == nil {
		t.Fatal("empty URL accepted")
	}
}
