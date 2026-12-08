package notify

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func text(title string) Input {
	return Input{Title: title, Action: Action{Kind: ActionText, Text: "hello"}}
}

func TestStoreLifecycleAndPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notifications.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	old, err := s.Add(text("old"), base)
	if err != nil {
		t.Fatal(err)
	}
	newer, err := s.Add(text("new"), base.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if list := s.List(); len(list) != 2 || list[0].ID != newer.ID || list[1].ID != old.ID {
		t.Fatalf("not newest first: %+v", list)
	}

	seen, err := s.MarkSeen(old.ID, base.Add(time.Hour))
	if err != nil || !seen.Seen() {
		t.Fatalf("mark seen: %v", err)
	}
	again, _ := s.MarkSeen(old.ID, base.Add(2*time.Hour))
	if !again.SeenAt.Equal(base.Add(time.Hour)) {
		t.Fatal("a second mark must keep the first time")
	}

	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("file mode: %v %v", info, err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	got, err := reopened.Get(old.ID)
	if err != nil || !got.Seen() || got.Title != "old" {
		t.Fatalf("persisted: %+v %v", got, err)
	}

	if err := reopened.Delete(old.ID); err != nil {
		t.Fatal(err)
	}
	if err := reopened.Delete(old.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}
	ids, err := reopened.DeleteAll()
	if err != nil || len(ids) != 1 || ids[0] != newer.ID || len(reopened.List()) != 0 {
		t.Fatalf("delete all: %v %v", ids, err)
	}
}

func TestStoreKeepsOnlyTheNewest(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "n.json"))
	if err != nil {
		t.Fatal(err)
	}
	base := time.Now()
	var first Notification
	for i := range MaxKept + 1 {
		n, err := s.Add(text("n"), base.Add(time.Duration(i)*time.Second))
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = n
		}
	}
	if len(s.List()) != MaxKept {
		t.Fatalf("kept %d", len(s.List()))
	}
	if _, err := s.Get(first.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("the oldest should be dropped first")
	}
}

func TestValidate(t *testing.T) {
	cases := map[string]Input{
		"no title":      {Action: Action{Kind: ActionText, Text: "x"}},
		"no action":     {Title: "t"},
		"two fields":    {Title: "t", Action: Action{Kind: ActionText, Text: "x", URL: "https://a.b"}},
		"wrong field":   {Title: "t", Action: Action{Kind: ActionWeb, Text: "https://a.b"}},
		"file url":      {Title: "t", Action: Action{Kind: ActionWeb, URL: "file:///etc/passwd"}},
		"app url":       {Title: "t", Action: Action{Kind: ActionWeb, URL: "/Applications/Calculator.app"}},
		"no host":       {Title: "t", Action: Action{Kind: ActionWeb, URL: "https://"}},
		"unknown kind":  {Title: "t", Action: Action{Kind: "shell", Text: "rm"}},
		"mission no id": {Title: "t", Action: Action{Kind: ActionMission, Text: "x"}},
	}
	for name, in := range cases {
		if err := in.Validate(); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: want ErrInvalid, got %v", name, err)
		}
	}
	for _, in := range []Input{
		text("t"),
		{Title: "t", Action: Action{Kind: ActionWeb, URL: "https://gitlab.example.com/x/-/merge_requests/1"}},
		{Title: "t", Action: Action{Kind: ActionMission, MissionID: "ms_1"}},
	} {
		if err := in.Validate(); err != nil {
			t.Errorf("%+v: %v", in, err)
		}
	}
}
