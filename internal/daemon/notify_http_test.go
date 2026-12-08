package daemon

import (
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/justinrush/q/internal/api"
	"github.com/justinrush/q/internal/notify"
)

func enableNotify(t *testing.T, svc *Service) {
	t.Helper()
	store, err := notify.Open(filepath.Join(t.TempDir(), "notifications.json"))
	if err != nil {
		t.Fatal(err)
	}
	svc.notify = store
}

func wantStatus(t *testing.T, err error, code int) {
	t.Helper()
	status, ok := errors.AsType[*api.StatusError](err)
	if !ok || status.Code != code {
		t.Fatalf("want HTTP %d, got %v", code, err)
	}
}

func nextFrame(t *testing.T, frames <-chan []byte) string {
	t.Helper()
	select {
	case f := <-frames:
		return string(f)
	case <-time.After(2 * time.Second):
		t.Fatal("no event broadcast")
		return ""
	}
}

func TestNotificationHTTPClientLifecycle(t *testing.T) {
	srv, _, base := newTestServer(t)
	enableNotify(t, srv.svc)
	ms := launchedServiceMission(t, srv.svc)
	client := api.NewClient(api.Handle{Addr: strings.TrimPrefix(base, "http://"), Token: testToken})
	_, frames := srv.svc.hub.Subscribe()

	text, err := client.CreateNotification(t.Context(), notify.Input{Title: "Build done", Source: string(ms.ID), Action: notify.Action{Kind: notify.ActionText, Text: "green"}})
	if err != nil || !strings.HasPrefix(text.ID, "ntf_") || text.Seen() {
		t.Fatalf("create: %+v %v", text, err)
	}
	if f := nextFrame(t, frames); !strings.Contains(f, "event: notification") || !strings.Contains(f, text.ID) {
		t.Fatalf("create frame: %s", f)
	}

	// A mission can be named rather than given by id.
	byName, err := client.CreateNotification(t.Context(), notify.Input{Title: "Open it", Action: notify.Action{Kind: notify.ActionMission, MissionID: ms.Name}})
	if err != nil || byName.Action.MissionID != string(ms.ID) {
		t.Fatalf("mission by name: %+v %v", byName, err)
	}
	nextFrame(t, frames)

	list, err := client.ListNotifications(t.Context())
	if err != nil || len(list) != 2 || list[0].ID != byName.ID {
		t.Fatalf("list: %+v %v", list, err)
	}

	seen, err := client.MarkNotificationSeen(t.Context(), text.ID)
	if err != nil || !seen.Seen() {
		t.Fatalf("seen: %v", err)
	}
	if f := nextFrame(t, frames); !strings.Contains(f, "seenAt") {
		t.Fatalf("seen frame: %s", f)
	}

	acked, err := client.AckNotification(t.Context(), text.ID)
	if err != nil || len(acked.Deleted) != 1 {
		t.Fatalf("ack: %+v %v", acked, err)
	}
	if f := nextFrame(t, frames); !strings.Contains(f, `"deleted":["`+text.ID+`"]`) {
		t.Fatalf("ack frame: %s", f)
	}
	_, err = client.AckNotification(t.Context(), text.ID)
	wantStatus(t, err, http.StatusNotFound)

	all, err := client.AckAllNotifications(t.Context())
	if err != nil || len(all.Deleted) != 1 || all.Deleted[0] != byName.ID {
		t.Fatalf("ack all: %+v %v", all, err)
	}
}

func TestNotificationHTTPRejectsBadInput(t *testing.T) {
	srv, c, base := newTestServer(t)
	enableNotify(t, srv.svc)
	client := api.NewClient(api.Handle{Addr: strings.TrimPrefix(base, "http://"), Token: testToken})

	_, err := client.CreateNotification(t.Context(), notify.Input{Title: "x", Action: notify.Action{Kind: notify.ActionMission, MissionID: "ms_missing"}})
	wantStatus(t, err, http.StatusBadRequest)
	_, err = client.CreateNotification(t.Context(), notify.Input{Title: "x", Action: notify.Action{Kind: notify.ActionWeb, URL: "file:///etc/hosts"}})
	wantStatus(t, err, http.StatusBadRequest)

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, base+"/v1/notifications", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("unauthenticated list: %d", resp.StatusCode)
	}
}

func TestNotificationHTTPWithoutStoreConflicts(t *testing.T) {
	_, _, base := newTestServer(t)
	client := api.NewClient(api.Handle{Addr: strings.TrimPrefix(base, "http://"), Token: testToken})
	_, err := client.ListNotifications(t.Context())
	wantStatus(t, err, http.StatusConflict)
}
