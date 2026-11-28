package config

import (
	"reflect"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestPluginConfigUnknownKeys(t *testing.T) {
	const src = `
provider:
  type: docker
notifiers:
  - type: ntfy
    name: alerts
    url: http://ntfy.example.com
    topic: t
    config:
      priority: 3
  - type: telegram
    config:
      token: x
`
	var cfg Config
	if err := yaml.Unmarshal([]byte(src), &cfg); err != nil {
		t.Fatal(err)
	}
	if got := cfg.Notifiers[0].UnknownKeys; !reflect.DeepEqual(got, []string{"url", "topic"}) {
		t.Fatalf("notifiers[0] unknown = %v, want [url topic]", got)
	}
	if n := cfg.Notifiers[0]; n.Type != "ntfy" || n.Name != "alerts" || n.Config["priority"] != 3 {
		t.Fatalf("known fields not decoded: %+v", n)
	}
	if got := cfg.Notifiers[1].UnknownKeys; got != nil {
		t.Fatalf("notifiers[1] unknown = %v, want none", got)
	}
	if got := cfg.Provider.UnknownKeys; got != nil {
		t.Fatalf("provider unknown = %v, want none", got)
	}
}
