package telegram

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestMessageThreadID(t *testing.T) {
	var sent bool
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.FormValue("message_thread_id")
		_, sent = r.Form["message_thread_id"]
		fmt.Fprint(w, `{"ok":true}`)
	}))
	defer srv.Close()

	for _, tc := range []struct {
		name string
		val  any
		want string
	}{
		{"unset", nil, ""}, {"empty", "", ""}, {"number", 42, "42"}, {"string", " 42 ", "42"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := map[string]any{"token": "1:x", "chat_id": "-1001", "api_url": srv.URL}
			if tc.val != nil {
				cfg["message_thread_id"] = tc.val
			}
			n, err := New(cfg)
			if err != nil {
				t.Fatal(err)
			}
			if err := n.Notify(context.Background(), manyUpdates(1)); err != nil {
				t.Fatal(err)
			}
			if got != tc.want || sent != (tc.want != "") {
				t.Fatalf("message_thread_id = %q (sent=%v), want %q", got, sent, tc.want)
			}
		})
	}

	for _, bad := range []any{0, -5, "general", 1.5, true} {
		if _, err := New(map[string]any{"token": "1:x", "chat_id": "1", "message_thread_id": bad}); err == nil {
			t.Errorf("message_thread_id %v accepted", bad)
		}
	}
}
