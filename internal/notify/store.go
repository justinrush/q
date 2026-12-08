// Package notify keeps the notifications that missions and watchers raise for
// the human: each one pops up on the board once and stays listed until acked.
package notify

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Limits keep one runaway watcher from filling the file or the board.
const (
	MaxTitle = 200
	MaxBody  = 4 << 10
	MaxText  = 64 << 10
	MaxURL   = 2 << 10
	// MaxKept is how many notifications are kept; past it the oldest go first,
	// since an unacked backlog that large is no longer being read.
	MaxKept = 500
)

var (
	ErrInvalid  = errors.New("invalid notification")
	ErrNotFound = errors.New("notification not found")
)

// ActionKind is what selecting a notification does.
type ActionKind string

const (
	ActionText    ActionKind = "text"
	ActionWeb     ActionKind = "web"
	ActionMission ActionKind = "mission"
)

// Action carries exactly the one field its kind uses.
type Action struct {
	Kind      ActionKind `json:"kind"`
	Text      string     `json:"text,omitempty"`
	URL       string     `json:"url,omitempty"`
	MissionID string     `json:"missionId,omitempty"`
}

// Input is what a caller supplies; the store assigns the rest.
type Input struct {
	Title  string `json:"title"`
	Body   string `json:"body,omitempty"`
	Action Action `json:"action"`
	// Source is the mission that raised it, if any.
	Source string `json:"source,omitempty"`
}

type Notification struct {
	Input
	ID        string    `json:"id"`
	CreatedAt time.Time `json:"createdAt"`
	// SeenAt is when a board first popped it up. It is what stops a second
	// board, or the same board reopened, from popping it up again.
	SeenAt time.Time `json:"seenAt,omitzero"`
}

// Seen reports whether a board has already popped it up.
func (n Notification) Seen() bool { return !n.SeenAt.IsZero() }

// Validate checks an input on its own. Whether a mission action names a real
// mission is the daemon's question, since only it holds the missions.
func (in Input) Validate() error {
	switch {
	case strings.TrimSpace(in.Title) == "":
		return fmt.Errorf("%w: title is required", ErrInvalid)
	case len(in.Title) > MaxTitle:
		return fmt.Errorf("%w: title exceeds %d bytes", ErrInvalid, MaxTitle)
	case len(in.Body) > MaxBody:
		return fmt.Errorf("%w: body exceeds %d bytes", ErrInvalid, MaxBody)
	}
	a := in.Action
	set := 0
	for _, v := range []string{a.Text, a.URL, a.MissionID} {
		if v != "" {
			set++
		}
	}
	if set != 1 {
		return fmt.Errorf("%w: exactly one of text, url or mission is required", ErrInvalid)
	}
	switch a.Kind {
	case ActionText:
		if a.Text == "" || len(a.Text) > MaxText {
			return fmt.Errorf("%w: text action needs text up to %d bytes", ErrInvalid, MaxText)
		}
	case ActionWeb:
		return validateURL(a.URL)
	case ActionMission:
		if strings.TrimSpace(a.MissionID) == "" {
			return fmt.Errorf("%w: mission action needs a mission", ErrInvalid)
		}
	default:
		return fmt.Errorf("%w: action kind must be text, web or mission", ErrInvalid)
	}
	return nil
}

// validateURL admits only web pages, because the board hands the URL to the
// OS opener, which would just as happily launch an application or a file.
func validateURL(raw string) error {
	if len(raw) > MaxURL {
		return fmt.Errorf("%w: url exceeds %d bytes", ErrInvalid, MaxURL)
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("%w: url must be an absolute http or https URL", ErrInvalid)
	}
	return nil
}

type disk struct {
	Version       int                     `json:"version"`
	Notifications map[string]Notification `json:"notifications"`
}

// Store has one writer process, the daemon. Its mutex serializes requests.
type Store struct {
	mu   sync.RWMutex
	path string
	data disk
}

func Open(path string) (*Store, error) {
	s := &Store{path: path, data: disk{Version: 1, Notifications: map[string]Notification{}}}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading notifications: %w", err)
	}
	var d disk
	if err := json.Unmarshal(b, &d); err != nil {
		return nil, fmt.Errorf("reading notifications: %w", err)
	}
	if d.Version != 1 {
		return nil, fmt.Errorf("reading notifications: unsupported version %d", d.Version)
	}
	if d.Notifications != nil {
		s.data = d
	}
	return s, nil
}

func NewID() string { return "ntf_" + strings.ToLower(rand.Text()[:12]) }

// Add stores a new notification.
func (s *Store) Add(in Input, now time.Time) (Notification, error) {
	if err := in.Validate(); err != nil {
		return Notification{}, err
	}
	n := Notification{Input: in, ID: NewID(), CreatedAt: now}
	err := s.mutate(func(m map[string]Notification) error {
		m[n.ID] = n
		for _, old := range newestFirst(m)[min(len(m), MaxKept):] {
			delete(m, old.ID)
		}
		return nil
	})
	return n, err
}

// List returns every notification, newest first.
func (s *Store) List() []Notification {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return newestFirst(s.data.Notifications)
}

func (s *Store) Get(id string) (Notification, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	n, ok := s.data.Notifications[id]
	if !ok {
		return Notification{}, ErrNotFound
	}
	return n, nil
}

// MarkSeen records the first pop-up. Marking it again keeps the first time.
func (s *Store) MarkSeen(id string, now time.Time) (Notification, error) {
	var out Notification
	err := s.mutate(func(m map[string]Notification) error {
		n, ok := m[id]
		if !ok {
			return ErrNotFound
		}
		if !n.Seen() {
			n.SeenAt = now
			m[id] = n
		}
		out = n
		return nil
	})
	return out, err
}

// Delete acks a notification, which removes it.
func (s *Store) Delete(id string) error {
	return s.mutate(func(m map[string]Notification) error {
		if _, ok := m[id]; !ok {
			return ErrNotFound
		}
		delete(m, id)
		return nil
	})
}

// DeleteAll acks every notification and returns the ids removed.
func (s *Store) DeleteAll() ([]string, error) {
	var ids []string
	err := s.mutate(func(m map[string]Notification) error {
		for id := range m {
			ids = append(ids, id)
		}
		clear(m)
		return nil
	})
	slices.Sort(ids)
	return ids, err
}

func newestFirst(m map[string]Notification) []Notification {
	out := make([]Notification, 0, len(m))
	for _, n := range m {
		out = append(out, n)
	}
	SortNewestFirst(out)
	return out
}

// SortNewestFirst orders by creation time, newest first, with the id breaking
// ties so the order is stable across calls.
func SortNewestFirst(ns []Notification) {
	slices.SortFunc(ns, func(a, b Notification) int {
		if c := b.CreatedAt.Compare(a.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(b.ID, a.ID)
	})
}

func (s *Store) mutate(fn func(map[string]Notification) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := maps.Clone(s.data.Notifications)
	if err := fn(next); err != nil {
		return err
	}
	b, err := json.MarshalIndent(disk{Version: 1, Notifications: next}, "", "  ")
	if err != nil {
		return err
	}
	if err := atomicWrite(s.path, b); err != nil {
		return err
	}
	s.data.Notifications = next
	return nil
}

func atomicWrite(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".q-notify-*")
	if err != nil {
		return err
	}
	defer func() { _ = f.Close(); _ = os.Remove(f.Name()) }()
	if err = f.Chmod(0o600); err != nil {
		return err
	}
	if _, err = f.Write(b); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
