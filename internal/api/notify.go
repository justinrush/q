package api

import (
	"context"
	"net/http"
	"net/url"

	"github.com/justinrush/q/internal/notify"
)

// NotificationEvent is the payload of EventNotification. Exactly one of its
// fields is set: a notification added or changed, or the ids acked away.
type NotificationEvent struct {
	Notification *notify.Notification `json:"notification,omitempty"`
	Deleted      []string             `json:"deleted,omitempty"`
}

// AckResult reports which notifications an ack removed.
type AckResult struct {
	Deleted []string `json:"deleted"`
}

func (c *Client) CreateNotification(ctx context.Context, in notify.Input) (notify.Notification, error) {
	return send[notify.Notification](ctx, c, http.MethodPost, "/v1/notifications", in)
}

// ListNotifications returns every notification, newest first.
func (c *Client) ListNotifications(ctx context.Context) ([]notify.Notification, error) {
	return send[[]notify.Notification](ctx, c, http.MethodGet, "/v1/notifications", nil)
}

func (c *Client) MarkNotificationSeen(ctx context.Context, id string) (notify.Notification, error) {
	return send[notify.Notification](ctx, c, http.MethodPost, "/v1/notifications/"+url.PathEscape(id)+"/seen", nil)
}

// AckNotification removes one notification.
func (c *Client) AckNotification(ctx context.Context, id string) (AckResult, error) {
	return send[AckResult](ctx, c, http.MethodDelete, "/v1/notifications/"+url.PathEscape(id), nil)
}

// AckAllNotifications removes every notification.
func (c *Client) AckAllNotifications(ctx context.Context) (AckResult, error) {
	return send[AckResult](ctx, c, http.MethodDelete, "/v1/notifications", nil)
}
