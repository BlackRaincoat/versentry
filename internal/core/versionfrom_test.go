package core

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/BlackRaincoat/versentry/internal/config"
	"github.com/BlackRaincoat/versentry/internal/core/registrypass"
	"github.com/BlackRaincoat/versentry/internal/model"
	"github.com/BlackRaincoat/versentry/internal/provider"
)

func TestConfigVersion(t *testing.T) {
	env := []string{"PATH=/bin", "GOSU_VERSION=1.19", "MONGO_VERSION=9.0.9", "MONGO_VERSION_X=1", "ODD=1:13.1+maria~u", "EMPTY="}
	labels := map[string]string{"com.example.release": "2.4.0"}
	for source, want := range map[string]string{
		"env:MONGO_VERSION":         "9.0.9",
		"env:MONGO":                 "",
		"env:EMPTY":                 "",
		"env:ODD":                   "", // not a plain version string
		"label:com.example.release": "2.4.0",
		"label:com.example":         "",
	} {
		if got := configVersion(source, env, labels); got != want {
			t.Errorf("configVersion(%q) = %q, want %q", source, got, want)
		}
	}
}

// versionFromEngine: ignore_rebuilds on; MONGO_VERSION of the new and the running image.
func versionFromEngine(t *testing.T, published, running string) (*Engine, *agedRegistry) {
	t.Helper()
	reg := rebuiltTo("")
	reg.untrustedVersion = true // mongo: label inherited from ubuntu
	reg.env = []string{"MONGO_VERSION=" + published}
	eng := newRebuildEngine(t, reg, true, []config.RuleConfig{{Image: "org/app", VersionFrom: "env:MONGO_VERSION"}})
	eng.provider = &layeredProvider{
		modeTestProvider: modeTestProvider{localDigest: "sha256:localindex"},
		image:            provider.LocalImage{ID: "sha256:img1", Env: []string{"MONGO_VERSION=" + running}},
	}
	return eng, reg
}

func TestVersionFromTellsReleaseFromRebuild(t *testing.T) {
	mongo := digestApp(map[string]string{ociVersionLabel: "26.04"})

	eng, _ := versionFromEngine(t, "9.0.9", "9.0.9")
	if res := checkPass(t, eng, mongo); res.Status != statusUpToDate || res.Reason != sameVersionReason {
		t.Fatalf("rebuild: status=%s reason=%q", res.Status, res.Reason)
	}

	eng, reg := versionFromEngine(t, "9.0.9", "9.0.8")
	res := checkPass(t, eng, mongo)
	if res.Update == nil {
		t.Fatalf("release: status=%s reason=%q, want update", res.Status, res.Reason)
	}
	eng.lastPass = registrypass.New(slog.Default())
	batch := []model.UpdateAvailable{*res.Update}
	eng.DescribeUpdates(context.Background(), batch)
	if u := batch[0]; u.CurrentVersion != "9.0.8" || u.LatestVersion != "9.0.9" || u.Bump != model.BumpPatch {
		t.Fatalf("described = %+v", u)
	}
	if len(reg.createdCalls) != 1 {
		t.Fatalf("lookups = %v, want 1", reg.createdCalls)
	}
}

func TestVersionFromMissingVariableReportsAndWarnsOnce(t *testing.T) {
	eng, _ := versionFromEngine(t, "", "")
	var buf bytes.Buffer
	eng.log = slog.New(slog.NewTextHandler(&buf, nil))
	for range 2 {
		if res := checkPass(t, eng, digestApp(nil)); res.Update == nil {
			t.Fatalf("status=%s reason=%q, want update", res.Status, res.Reason)
		}
	}
	if n := strings.Count(buf.String(), "version_from: no usable version"); n != 1 {
		t.Fatalf("warnings = %d, want 1:\n%s", n, buf.String())
	}
}

func TestVersionFromLabelOverridesRule(t *testing.T) {
	cfg, err := NewConfigRuleResolver([]config.RuleConfig{{Image: "org/app", VersionFrom: "env:A"}}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	chain := NewChainRuleResolver(cfg, NewLabelRuleResolver(slog.Default()))
	for label, want := range map[string]string{"": "env:A", "label:org.example.v": "label:org.example.v", "A_VERSION": "env:A"} {
		rule := chain.RuleFor(RuleQuery{Image: "org/app", Labels: map[string]string{labelVersionFrom: label}})
		if rule == nil || rule.VersionFrom != want {
			t.Errorf("label %q: rule = %+v, want %q", label, rule, want)
		}
	}
}
