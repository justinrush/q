package copilot

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestReadModels(t *testing.T) {
	for name, tc := range map[string]struct {
		reply   string
		wantErr string
	}{
		"discovered models": {
			reply: `{"jsonrpc":"2.0","id":1,"result":{"models":[{"id":"example","name":"Example","supportedReasoningEfforts":["low","high"]}]}}`,
		},
		"sign-in required": {
			reply:   `{"jsonrpc":"2.0","id":1,"error":{"code":-32603,"message":"Not authenticated. Please authenticate first."}}`,
			wantErr: "sign in to Copilot CLI to discover models",
		},
	} {
		t.Run(name, func(t *testing.T) {
			const notification = `{"jsonrpc":"2.0","method":"notification"}`
			wire := fmt.Sprintf("Content-Length: %d\r\n\r\n%sContent-Length: %d\r\n\r\n%s",
				len(notification), notification, len(tc.reply), tc.reply)
			models, err := readModels(strings.NewReader(wire))
			set := modelSet(models, []string{"example", "configured"}, err)
			if set.Err != tc.wantErr {
				t.Fatalf("probe error = %q, want %q", set.Err, tc.wantErr)
			}
			if set.Default != "auto" || len(set.Options) != 3 {
				t.Fatalf("unexpected model set: %+v", set)
			}
			if tc.wantErr == "" && !slices.Equal(set.Efforts("example"), []string{"low", "high"}) {
				t.Fatalf("unexpected efforts: %v", set.Efforts("example"))
			}
		})
	}
}
