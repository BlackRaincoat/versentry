package telegram

import (
	"context"
	"fmt"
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

func TestNotifySplitsLongDigest(t *testing.T) {
	var texts []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		text := r.FormValue("text")
		if messageLen(text) > maxMessageLen { // as Telegram does
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"ok":false,"error_code":400,"description":"Bad Request: message is too long"}`)
			return
		}
		texts = append(texts, text)
		fmt.Fprint(w, `{"ok":true}`)
	}))
	defer srv.Close()
	n, err := New(map[string]any{"token": "1:x", "chat_id": "1", "api_url": srv.URL, "instance_name": "prod"})
	if err != nil {
		t.Fatal(err)
	}

	if err := n.Notify(context.Background(), manyUpdates(10)); err != nil || len(texts) != 1 {
		t.Fatalf("10 updates: err=%v messages=%d, want one message", err, len(texts))
	}

	texts = nil
	if err := n.Notify(context.Background(), manyUpdates(120)); err != nil {
		t.Fatal(err)
	}
	if len(texts) < 2 {
		t.Fatalf("messages = %d, want a split", len(texts))
	}
	all := strings.Join(texts, "\n")
	for i := 0; i < 120; i++ {
		if c := strings.Count(all, fmt.Sprintf("<b>service-%03d</b>", i)); c != 1 {
			t.Errorf("service-%03d sent %d times", i, c)
		}
	}
	for i, text := range texts {
		items := strings.Count(text, "<b>service-")
		if !strings.Contains(text, fmt.Sprintf("%d updates", items)) {
			t.Errorf("message %d: header does not match its %d items: %.60q", i, items, text)
		}
		if strings.Count(text, "<b>") != strings.Count(text, "</b>") {
			t.Errorf("message %d: markup cut", i)
		}
	}
}

func TestMessageLenCountsUTF16(t *testing.T) {
	if got := messageLen("aя📦"); got != 4 {
		t.Fatalf("messageLen = %d, want 4", got)
	}
}
