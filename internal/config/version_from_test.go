package config

import "testing"

func TestValidateVersionFrom(t *testing.T) {
	for in, ok := range map[string]bool{
		"env:PG_VERSION":        true,
		"label:org.example.ver": true,
		"PG_VERSION":            false,
		"env:":                  false,
		"env:PG VERSION":        false,
		"env:PG-VERSION":        false,
		"label:":                false,
		"tag:semver":            false,
	} {
		err := validateRules([]RuleConfig{{Image: "postgres", VersionFrom: in}})
		if (err == nil) != ok {
			t.Errorf("version_from %q: err = %v, want ok=%v", in, err, ok)
		}
	}
}
