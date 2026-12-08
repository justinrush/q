package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/justinrush/q/internal/notify"
	"github.com/spf13/cobra"
)

func buildNotifySubcommand() *cobra.Command {
	var asJSON bool
	root := &cobra.Command{
		Use:     "notify",
		Aliases: []string{"notif", "notification", "notifications"},
		Short:   "Raise and manage notifications on the board",
		Long: "A notification pops up on the board, one modal at a time, and stays listed " +
			"(newest first, on the ! tab) until it is acked. Selecting one runs its action: " +
			"show text, open a web page, or open a mission.",
	}
	root.PersistentFlags().BoolVar(&asJSON, "json", false, "Print JSON")
	root.AddCommand(notifyAddCommand(&asJSON), notifyListCommand(&asJSON), notifyAckCommand(&asJSON))
	return root
}

// notifyFlags are the add command's inputs, kept apart from the daemon call so
// the rules about them can be tested without one.
type notifyFlags struct {
	title, body, text, url, mission, source string
}

// input turns the flags into a notification. stdin is read only for --text -.
func (f notifyFlags) input(stdin io.Reader) (notify.Input, error) {
	set := 0
	for _, v := range []string{f.text, f.url, f.mission} {
		if v != "" {
			set++
		}
	}
	if set != 1 {
		return notify.Input{}, errors.New("exactly one of --text, --url or --mission is required")
	}
	in := notify.Input{Title: f.title, Body: f.body, Source: f.source}
	if in.Source == "" {
		in.Source = os.Getenv("Q_MISSION_ID")
	}
	switch {
	case f.text != "":
		text := f.text
		if text == "-" {
			b, err := io.ReadAll(io.LimitReader(stdin, notify.MaxText+1))
			if err != nil {
				return in, err
			}
			text = strings.TrimRight(string(b), "\n")
		}
		in.Action = notify.Action{Kind: notify.ActionText, Text: text}
	case f.url != "":
		in.Action = notify.Action{Kind: notify.ActionWeb, URL: f.url}
	default:
		in.Action = notify.Action{Kind: notify.ActionMission, MissionID: f.mission}
	}
	return in, in.Validate()
}

func notifyAddCommand(asJSON *bool) *cobra.Command {
	var f notifyFlags
	cmd := &cobra.Command{
		Use:   "add",
		Short: "Raise a notification",
		Example: `  q notify add --title "Build done" --text "All green"
  q notify add --title "MR ready" --body "!123 is approved" --url https://gitlab.example.com/x/-/merge_requests/123
  q notify add --title "Needs you" --mission "$Q_MISSION_ID"
  some-report | q notify add --title "Report" --text -`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			in, err := f.input(cmd.InOrStdin())
			if err != nil {
				return err
			}
			c, err := connectDaemon(cmd.Context())
			if err != nil {
				return err
			}
			n, err := c.CreateNotification(cmd.Context(), in)
			if err != nil {
				return err
			}
			if *asJSON {
				return json.NewEncoder(cmd.OutOrStdout()).Encode(n)
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), n.ID)
			return err
		},
	}
	cmd.Flags().StringVar(&f.title, "title", "", "Headline (required)")
	cmd.Flags().StringVar(&f.body, "body", "", "Short detail shown in the pop-up")
	cmd.Flags().StringVar(&f.text, "text", "", "Action: text to display when selected, or - for stdin")
	cmd.Flags().StringVar(&f.url, "url", "", "Action: http(s) URL to open in the browser")
	cmd.Flags().StringVar(&f.mission, "mission", "", "Action: mission id or exact name to open")
	cmd.Flags().StringVar(&f.source, "source", "", "Mission that raised it (default Q_MISSION_ID)")
	_ = cmd.MarkFlagRequired("title")
	cmd.MarkFlagsMutuallyExclusive("text", "url", "mission")
	cmd.MarkFlagsOneRequired("text", "url", "mission")
	return cmd
}

func notifyListCommand(asJSON *bool) *cobra.Command {
	return &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List notifications, newest first",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := connectDaemon(cmd.Context())
			if err != nil {
				return err
			}
			ns, err := c.ListNotifications(cmd.Context())
			if err != nil {
				return err
			}
			return printNotifications(cmd.OutOrStdout(), ns, *asJSON, time.Now())
		},
	}
}

func printNotifications(w io.Writer, ns []notify.Notification, asJSON bool, now time.Time) error {
	if asJSON {
		if ns == nil {
			ns = []notify.Notification{}
		}
		return json.NewEncoder(w).Encode(ns)
	}
	if len(ns) == 0 {
		_, err := fmt.Fprintln(w, "No notifications.")
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ID\tAGE\tACTION\tTITLE")
	for _, n := range ns {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", n.ID, notifyAge(now.Sub(n.CreatedAt)), n.Action.Kind, n.Title)
	}
	return tw.Flush()
}

func notifyAge(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

func notifyAckCommand(asJSON *bool) *cobra.Command {
	var all bool
	cmd := &cobra.Command{
		Use:     "ack <id>...",
		Aliases: []string{"dismiss"},
		Short:   "Ack (remove) notifications",
		RunE: func(cmd *cobra.Command, args []string) error {
			if all == (len(args) > 0) {
				return errors.New("give notification ids or --all, not both")
			}
			c, err := connectDaemon(cmd.Context())
			if err != nil {
				return err
			}
			var deleted []string
			if all {
				res, err := c.AckAllNotifications(cmd.Context())
				if err != nil {
					return err
				}
				deleted = res.Deleted
			}
			for _, id := range args {
				res, err := c.AckNotification(cmd.Context(), id)
				if err != nil {
					return fmt.Errorf("%s: %w", id, err)
				}
				deleted = append(deleted, res.Deleted...)
			}
			if *asJSON {
				return json.NewEncoder(cmd.OutOrStdout()).Encode(map[string][]string{"deleted": deleted})
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Acked %d notification(s)\n", len(deleted))
			return err
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "Ack every notification")
	return cmd
}
