// Package headers parses and applies user-defined HTTP headers for notifiers
// (webhook, ntfy). Values may reference the environment ($VAR / ${VAR}) so
// secrets stay out of the YAML; they are never logged.
package headers

import (
	"fmt"
	"net/http"
	"os"
	"strings"
)

// Parse reads the optional "headers" map from a notifier config. component
// prefixes errors ("ntfy config: headers.X-Foo must be a string").
func Parse(cfg map[string]any, component string) (http.Header, error) {
	raw, ok := cfg["headers"]
	if !ok || raw == nil {
		return make(http.Header), nil
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s config: headers must be a map", component)
	}
	h := make(http.Header)
	for k, v := range m {
		key := strings.TrimSpace(k)
		if key == "" {
			continue
		}
		val, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("%s config: headers.%s must be a string", component, k)
		}
		h.Set(key, os.ExpandEnv(strings.TrimSpace(val)))
	}
	return h, nil
}

// Apply sets every header on req, replacing values the request already had
// for the same key.
func Apply(req *http.Request, h http.Header) {
	for k, vals := range h {
		req.Header.Del(k)
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}
}
