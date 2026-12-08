package daemon

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/justinrush/q/internal/api"
	"github.com/justinrush/q/internal/mission"
	"github.com/justinrush/q/internal/notify"
)

// WithNotify gives the service its notification store. Without one the
// notification routes answer with a conflict.
func WithNotify(store *notify.Store) Option {
	return func(s *Service) { s.notify = store }
}

func notifyError(err error) error {
	switch {
	case errors.Is(err, notify.ErrInvalid):
		return fmt.Errorf("%w: %v", ErrInvalid, err)
	case errors.Is(err, notify.ErrNotFound):
		return fmt.Errorf("%w: %v", ErrNotFound, err)
	}
	return err
}

var errNotifyUnavailable = fmt.Errorf("%w: notifications are unavailable", ErrConflict)

// CreateNotification stores a notification and tells every open board, which
// is what makes it pop up.
func (s *Service) CreateNotification(in notify.Input) (notify.Notification, error) {
	if s.notify == nil {
		return notify.Notification{}, errNotifyUnavailable
	}
	if in.Action.Kind == notify.ActionMission {
		id, err := s.notificationMission(in.Action.MissionID)
		if err != nil {
			return notify.Notification{}, err
		}
		in.Action.MissionID = string(id)
	}
	n, err := s.notify.Add(in, s.now())
	if err != nil {
		return n, notifyError(err)
	}
	s.publishNotification(n)
	return n, nil
}

// notificationMission accepts a mission's id or its exact name, so a template can
// name a mission without knowing its id. A name shared by two missions is
// refused rather than guessed at.
func (s *Service) notificationMission(ref string) (mission.MissionID, error) {
	if ms, ok := s.store.Mission(mission.MissionID(ref)); ok {
		return ms.ID, nil
	}
	var found []mission.MissionID
	for _, ms := range s.store.Snapshot().Missions {
		if ms.Name == ref {
			found = append(found, ms.ID)
		}
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		return "", fmt.Errorf("%w: no mission %q", ErrInvalid, ref)
	default:
		return "", fmt.Errorf("%w: %d missions are named %q; use the id", ErrInvalid, len(found), ref)
	}
}

func (s *Service) MarkNotificationSeen(id string) (notify.Notification, error) {
	if s.notify == nil {
		return notify.Notification{}, errNotifyUnavailable
	}
	before, err := s.notify.Get(id)
	if err != nil {
		return before, notifyError(err)
	}
	n, err := s.notify.MarkSeen(id, s.now())
	if err != nil {
		return n, notifyError(err)
	}
	if !before.Seen() {
		s.publishNotification(n)
	}
	return n, nil
}

// AckNotification removes one notification, or every one when id is empty.
func (s *Service) AckNotification(id string) (api.AckResult, error) {
	if s.notify == nil {
		return api.AckResult{}, errNotifyUnavailable
	}
	var ids []string
	if id == "" {
		var err error
		if ids, err = s.notify.DeleteAll(); err != nil {
			return api.AckResult{}, notifyError(err)
		}
	} else {
		if err := s.notify.Delete(id); err != nil {
			return api.AckResult{}, notifyError(err)
		}
		ids = []string{id}
	}
	if len(ids) > 0 && s.hub != nil {
		s.hub.Broadcast(api.EventNotification, api.NotificationEvent{Deleted: ids})
	}
	return api.AckResult{Deleted: ids}, nil
}

func (s *Service) publishNotification(n notify.Notification) {
	if s.hub != nil {
		s.hub.Broadcast(api.EventNotification, api.NotificationEvent{Notification: &n})
	}
}

func (s *Server) notifyRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/notifications", func(w http.ResponseWriter, _ *http.Request) {
		if s.svc.notify == nil {
			notifyReply(w, nil, errNotifyUnavailable)
			return
		}
		writeJSON(w, http.StatusOK, s.svc.notify.List())
	})
	mux.HandleFunc("POST /v1/notifications", func(w http.ResponseWriter, r *http.Request) {
		var in notify.Input
		if !decode(w, r, &in) {
			return
		}
		out, err := s.svc.CreateNotification(in)
		notifyReply(w, out, err)
	})
	mux.HandleFunc("POST /v1/notifications/{id}/seen", func(w http.ResponseWriter, r *http.Request) {
		out, err := s.svc.MarkNotificationSeen(r.PathValue("id"))
		notifyReply(w, out, err)
	})
	mux.HandleFunc("DELETE /v1/notifications/{id}", func(w http.ResponseWriter, r *http.Request) {
		out, err := s.svc.AckNotification(r.PathValue("id"))
		notifyReply(w, out, err)
	})
	mux.HandleFunc("DELETE /v1/notifications", func(w http.ResponseWriter, _ *http.Request) {
		out, err := s.svc.AckNotification("")
		notifyReply(w, out, err)
	})
}

func notifyReply(w http.ResponseWriter, out any, err error) {
	if err != nil {
		writeServiceError(w, notifyError(err))
		return
	}
	writeJSON(w, http.StatusOK, out)
}
