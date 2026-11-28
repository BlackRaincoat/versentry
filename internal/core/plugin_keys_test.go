package core

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/BlackRaincoat/versentry/internal/config"
)

func TestWarnUnknownPluginKeys(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))
	cfg := &config.Config{
		Provider:   config.PluginConfig{Type: "docker"},
		Registries: []config.PluginConfig{{Type: "oci", UnknownKeys: []string{"host"}}},
		Notifiers: []config.PluginConfig{
			{Type: "telegram"},
			{Type: "ntfy", UnknownKeys: []string{"url", "topic"}},
		},
	}
	warnUnknownPluginKeys(cfg, log)
	out := buf.String()
	if n := strings.Count(out, "level=WARN"); n != 2 {
		t.Fatalf("want 2 WARN lines, got %d:\n%s", n, out)
	}
	for _, want := range []string{"section=registries[0]", "keys=host", "section=notifiers[1]", "keys=url,topic"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
}
