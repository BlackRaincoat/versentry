package ntfy

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/BlackRaincoat/versentry/internal/model"
)

func manyUpdates(n int) []model.UpdateAvailable {
	out := make([]model.UpdateAvailable, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, model.UpdateAvailable{
			Container: model.Container{Name: fmt.Sprintf("service-%03d", i),
				Labels: map[string]string{"org.opencontainers.image.source": "https://github.com/example/service"}},
			Host: "ghcr.io", Repo: "example/service", CurrentTag: "1.24.3", LatestTag: "1.25.0",
		})
	}
	return out
}

// limitServer answers as an ntfy server with attachments off.
func limitServer(t *testing.T, got *[]publishPayload) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if len(body) >= 8192 {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		var p publishPayload
		if err := json.Unmarshal(body, &p); err != nil {
			t.Error(err)
		}
		if len(p.Message) >= 4096 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		*got = append(*got, p)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestNotifySplitsLongDigest(t *testing.T) {
	for name, tmpl := range map[string]string{
		"default":  "",
		"cyrillic": "**{{.Container}}**: доступно обновление образа {{.Change}}\n\n",
		// "<" takes 6 bytes in JSON: the request limit is hit before the text one.
		"json escapes": "**{{.Container}}** <<<<<<<<<<<<<<<<<<<<<<<<<<<<<<\n\n",
	} {
		t.Run(name, func(t *testing.T) {
			var got []publishPayload
			srv := limitServer(t, &got)
			cfg := map[string]any{"url": srv.URL, "topic": "t"}
			if tmpl != "" {
				cfg["item_template"] = tmpl
			}
			n := newTestNotifier(t, cfg)

			if err := n.Notify(context.Background(), manyUpdates(5)); err != nil || len(got) != 1 {
				t.Fatalf("5 updates: err=%v messages=%d, want one message", err, len(got))
			}

			got = nil
			if err := n.Notify(context.Background(), manyUpdates(120)); err != nil {
				t.Fatal(err)
			}
			if len(got) < 2 {
				t.Fatalf("messages = %d, want a split", len(got))
			}
			sent := map[string]int{}
			for i, p := range got {
				items := strings.Count(p.Message, "**service-")
				if p.Title != messageTitle(items) {
					t.Errorf("message %d: title %q for %d items", i, p.Title, items)
				}
				for j := 0; j < 120; j++ {
					sent[fmt.Sprintf("%03d", j)] += strings.Count(p.Message, fmt.Sprintf("**service-%03d**", j))
				}
			}
			for id, c := range sent {
				if c != 1 {
					t.Errorf("service-%s sent %d times", id, c)
				}
			}
		})
	}
}
