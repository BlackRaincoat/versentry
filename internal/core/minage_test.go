package core

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/BlackRaincoat/versentry/internal/config"
	"github.com/BlackRaincoat/versentry/internal/core/registrypass"
	"github.com/BlackRaincoat/versentry/internal/imageref"
	"github.com/BlackRaincoat/versentry/internal/model"
	"github.com/BlackRaincoat/versentry/internal/registry"
)

var minAgeNow = time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)

// agedRegistry adds ImageInfo (registry.ImageInfoReader) to modeTestRegistry.
type agedRegistry struct {
	untrustedVersion bool // ImageInfo.VersionUntrusted
	modeTestRegistry
	created      map[string]time.Time // tag → created; missing = zero (unknown)
	versions     map[string]string    // tag → org.opencontainers.image.version
	createdErr   error
	createdCalls []string
	index        bool     // ImageInfo.Index
	diffIDs      []string // ImageInfo.DiffIDs
	env          []string // ImageInfo.Env
}

func (r *agedRegistry) ImageInfo(ctx context.Context, repo, tag string) (registry.ImageInfo, error) {
	r.createdCalls = append(r.createdCalls, tag)
	if r.createdErr != nil {
		return registry.ImageInfo{}, r.createdErr
	}
	return registry.ImageInfo{
		VersionUntrusted: r.untrustedVersion,
		Digest:           strings.TrimPrefix(r.remoteDigest, "sha256:"),
		Created:          r.created[tag],
		Version:          r.versions[tag],
		Index:            r.index,
		DiffIDs:          r.diffIDs,
		Env:              r.env,
	}, nil
}

func daysAgo(d float64) time.Time {
	return minAgeNow.Add(-time.Duration(d * float64(24*time.Hour)))
}

func newMinAgeEngine(t *testing.T, reg *agedRegistry, minAge time.Duration, rules []config.RuleConfig, localDigest string) *Engine {
	t.Helper()
	var resolver RuleResolver
	if rules != nil {
		r, err := NewConfigRuleResolver(rules, nil)
		if err != nil {
			t.Fatal(err)
		}
		resolver = r
	}
	eng := NewEngine(&modeTestProvider{localDigest: localDigest}, nil, config.Timeouts{
		Provider: config.Duration{Duration: time.Second},
		Registry: config.Duration{Duration: time.Second},
	}, slog.Default(), resolver, nil)
	eng.registries = append(eng.registries, reg)
	eng.SetMinAge(minAge)
	eng.now = func() time.Time { return minAgeNow }
	return eng
}

func checkOne(t *testing.T, eng *Engine, imageRef string) containerResult {
	t.Helper()
	res, err := eng.checkContainer(context.Background(), model.Container{Name: "app", ImageRef: imageRef}, registrypass.New(slog.Default()))
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestMinAgeSemverFallsBackToOlderCandidate(t *testing.T) {
	reg := &agedRegistry{
		modeTestRegistry: modeTestRegistry{host: imageref.DockerHubHost, listTags: []string{"1.0.0", "1.1.0", "1.2.0"}},
		created:          map[string]time.Time{"1.2.0": daysAgo(1), "1.1.0": daysAgo(10)},
	}
	res := checkOne(t, newMinAgeEngine(t, reg, 3*24*time.Hour, nil, ""), "org/app:1.0.0")

	if res.Status != statusUpdate || res.LatestTag != "1.1.0" || res.Update == nil || res.Update.LatestTag != "1.1.0" {
		t.Fatalf("status=%s latest=%q update=%+v, want update to 1.1.0", res.Status, res.LatestTag, res.Update)
	}
	if res.Update.Bump != model.BumpMinor {
		t.Fatalf("bump = %q, want minor (recomputed for the gated tag)", res.Update.Bump)
	}
	if got := strings.Join(reg.createdCalls, ","); got != "1.2.0,1.1.0" {
		t.Fatalf("age lookups = %s, want newest first then older", got)
	}
}

func TestMinAgeAllCandidatesYoungIsPending(t *testing.T) {
	reg := &agedRegistry{
		modeTestRegistry: modeTestRegistry{host: imageref.DockerHubHost, listTags: []string{"1.0.0", "1.1.0", "1.2.0"}},
		created:          map[string]time.Time{"1.2.0": daysAgo(0.5), "1.1.0": daysAgo(2)},
	}
	res := checkOne(t, newMinAgeEngine(t, reg, 3*24*time.Hour, nil, ""), "org/app:1.0.0")

	if res.Status != statusPending || res.Update != nil {
		t.Fatalf("status=%s update=%+v, want pending without update", res.Status, res.Update)
	}
	if res.LatestTag != "1.2.0" || !strings.Contains(res.Reason, "1.2.0 is 12h old, min_age 3d") {
		t.Fatalf("latest=%q reason=%q", res.LatestTag, res.Reason)
	}
	// 12h old of 3d: eligible 2.5 days after the check (2026-10-01 12:00 UTC).
	if !strings.HasSuffix(res.Reason, ", eligible 2026-10-04 00:00") {
		t.Fatalf("reason = %q, want the eligible date", res.Reason)
	}
}

func TestMinAgeDropsAllSpellingsOfYoungVersion(t *testing.T) {
	reg := &agedRegistry{
		modeTestRegistry: modeTestRegistry{host: imageref.DockerHubHost, listTags: []string{"8.2.0", "8.2.5", "8.3", "8.3.0"}},
		created:          map[string]time.Time{"8.3.0": daysAgo(1), "8.3": daysAgo(1), "8.2.5": daysAgo(9)},
	}
	res := checkOne(t, newMinAgeEngine(t, reg, 3*24*time.Hour, nil, ""), "org/app:8.2.0")

	if res.LatestTag != "8.2.5" {
		t.Fatalf("latest = %q, want 8.2.5", res.LatestTag)
	}
	if len(reg.createdCalls) != 2 {
		t.Fatalf("age lookups = %v, want 2 (8.3 and 8.3.0 are one version)", reg.createdCalls)
	}
}

func TestMinAgeProbeCap(t *testing.T) {
	tags := []string{"1.0.0", "1.1.0", "1.2.0", "1.3.0", "1.4.0", "1.5.0", "1.6.0", "1.7.0"}
	created := map[string]time.Time{}
	for _, tag := range tags[1:] {
		created[tag] = daysAgo(0.1)
	}
	created["1.1.0"] = daysAgo(30) // old enough, but beyond the probe cap
	reg := &agedRegistry{
		modeTestRegistry: modeTestRegistry{host: imageref.DockerHubHost, listTags: tags},
		created:          created,
	}
	res := checkOne(t, newMinAgeEngine(t, reg, 24*time.Hour, nil, ""), "org/app:1.0.0")

	if res.Status != statusPending || res.LatestTag != "1.7.0" {
		t.Fatalf("status=%s latest=%q, want pending on 1.7.0", res.Status, res.LatestTag)
	}
	if len(reg.createdCalls) != minAgeProbes {
		t.Fatalf("age lookups = %d, want cap %d", len(reg.createdCalls), minAgeProbes)
	}
}

func TestMinAgeUnknownCreatedIsNotDelayed(t *testing.T) {
	reg := &agedRegistry{
		modeTestRegistry: modeTestRegistry{host: imageref.DockerHubHost, listTags: []string{"1.0.0", "1.2.0"}},
		created:          map[string]time.Time{"1.2.0": time.Unix(0, 0)}, // reproducible build
	}
	res := checkOne(t, newMinAgeEngine(t, reg, 3*24*time.Hour, nil, ""), "org/app:1.0.0")
	if res.Status != statusUpdate || res.LatestTag != "1.2.0" {
		t.Fatalf("status=%s latest=%q, want update to 1.2.0", res.Status, res.LatestTag)
	}
}

func TestMinAgeFutureCreated(t *testing.T) {
	cases := []struct {
		name    string
		created time.Time
		want    checkStatus
	}{
		// Build host clock slightly ahead: brand new, still delayed.
		{"small skew is brand new", minAgeNow.Add(2 * time.Hour), statusPending},
		// Bogus far-future timestamp: unknown age, would otherwise pend forever.
		{"far future is unknown", time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC), statusUpdate},
		{"just past the skew window", minAgeNow.Add(maxCreatedSkew + time.Minute), statusUpdate},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reg := &agedRegistry{
				modeTestRegistry: modeTestRegistry{host: imageref.DockerHubHost, listTags: []string{"1.0.0", "1.2.0"}},
				created:          map[string]time.Time{"1.2.0": tc.created},
			}
			res := checkOne(t, newMinAgeEngine(t, reg, 3*24*time.Hour, nil, ""), "org/app:1.0.0")
			if res.Status != tc.want {
				t.Fatalf("status=%s latest=%q, want %s", res.Status, res.LatestTag, tc.want)
			}
		})
	}
}

func TestMinAgeRuleZeroDisablesForImage(t *testing.T) {
	reg := &agedRegistry{
		modeTestRegistry: modeTestRegistry{host: imageref.DockerHubHost, listTags: []string{"1.0.0", "1.2.0"}},
		created:          map[string]time.Time{"1.2.0": daysAgo(0.1)},
	}
	zero := config.Duration{}
	eng := newMinAgeEngine(t, reg, 3*24*time.Hour, []config.RuleConfig{{Image: "org/app", MinAge: &zero}}, "")
	res := checkOne(t, eng, "org/app:1.0.0")
	if res.Status != statusUpdate || res.LatestTag != "1.2.0" || len(reg.createdCalls) != 0 {
		t.Fatalf("status=%s latest=%q calls=%v, want immediate update and no age lookup", res.Status, res.LatestTag, reg.createdCalls)
	}
}

func TestMinAgeRuleEnablesWithoutGlobal(t *testing.T) {
	reg := &agedRegistry{
		modeTestRegistry: modeTestRegistry{host: imageref.DockerHubHost, listTags: []string{"1.0.0", "1.2.0"}},
		created:          map[string]time.Time{"1.2.0": daysAgo(1)},
	}
	week := config.Duration{Duration: 7 * 24 * time.Hour}
	eng := newMinAgeEngine(t, reg, 0, []config.RuleConfig{{Image: "org/app", MinAge: &week}}, "")
	if res := checkOne(t, eng, "org/app:1.0.0"); res.Status != statusPending {
		t.Fatalf("status = %s, want pending via rule min_age", res.Status)
	}
}

func TestMinAgeOffMakesNoAgeLookups(t *testing.T) {
	reg := &agedRegistry{
		modeTestRegistry: modeTestRegistry{host: imageref.DockerHubHost, listTags: []string{"1.0.0", "1.2.0"}},
		created:          map[string]time.Time{"1.2.0": daysAgo(0.1)},
	}
	res := checkOne(t, newMinAgeEngine(t, reg, 0, nil, ""), "org/app:1.0.0")
	if res.Status != statusUpdate || len(reg.createdCalls) != 0 {
		t.Fatalf("status=%s calls=%v, want update without age lookups", res.Status, reg.createdCalls)
	}
}

func TestMinAgeDigestPendingThenUpdate(t *testing.T) {
	for _, tc := range []struct {
		name string
		age  float64
		want checkStatus
	}{
		{"young rebuild pending", 1, statusPending},
		{"old rebuild notified", 5, statusUpdate},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reg := &agedRegistry{
				modeTestRegistry: modeTestRegistry{host: imageref.DockerHubHost, remoteDigest: "sha256:remote"},
				created:          map[string]time.Time{"latest": daysAgo(tc.age)},
			}
			res := checkOne(t, newMinAgeEngine(t, reg, 3*24*time.Hour, nil, "sha256:local"), "org/app:latest")
			if res.Status != tc.want {
				t.Fatalf("status = %s, want %s (%s)", res.Status, tc.want, res.Reason)
			}
			if tc.want == statusPending && (res.Update != nil || res.RemoteDigest != "sha256:remote") {
				t.Fatalf("pending digest result = %+v", res)
			}
		})
	}
}

func TestMinAgeDigestUpToDateMakesNoAgeLookup(t *testing.T) {
	reg := &agedRegistry{
		modeTestRegistry: modeTestRegistry{host: imageref.DockerHubHost, remoteDigest: "sha256:same"},
	}
	res := checkOne(t, newMinAgeEngine(t, reg, 3*24*time.Hour, nil, "sha256:same"), "org/app:latest")
	if res.Status != statusUpToDate || len(reg.createdCalls) != 0 {
		t.Fatalf("status=%s calls=%v", res.Status, reg.createdCalls)
	}
}

func TestMinAgeNumericFallsBack(t *testing.T) {
	reg := &agedRegistry{
		modeTestRegistry: modeTestRegistry{host: imageref.DockerHubHost, listTags: []string{"v0.63.1.3", "v0.63.1.4", "v0.63.2.0"}},
		created:          map[string]time.Time{"v0.63.2.0": daysAgo(0.2), "v0.63.1.4": daysAgo(8)},
	}
	res := checkOne(t, newMinAgeEngine(t, reg, 3*24*time.Hour, nil, ""), "metabase/metabase:v0.63.1.3")
	if res.Status != statusUpdate || res.LatestTag != "v0.63.1.4" {
		t.Fatalf("status=%s latest=%q, want numeric update to v0.63.1.4", res.Status, res.LatestTag)
	}
}

func TestMinAgeLookupTimeoutSkipsContainer(t *testing.T) {
	reg := &agedRegistry{
		modeTestRegistry: modeTestRegistry{host: imageref.DockerHubHost, listTags: []string{"1.0.0", "1.2.0"}},
		createdErr:       context.DeadlineExceeded,
	}
	res := checkOne(t, newMinAgeEngine(t, reg, 3*24*time.Hour, nil, ""), "org/app:1.0.0")
	if res.Status != statusSkipped || res.Update != nil || !strings.Contains(res.Reason, "image age") {
		t.Fatalf("status=%s reason=%q, want skipped until next pass", res.Status, res.Reason)
	}
}

func TestFormatAge(t *testing.T) {
	cases := map[time.Duration]string{
		0:                             "0m",
		20 * time.Minute:              "20m",
		5*time.Hour + 20*time.Minute:  "5h20m",
		28 * time.Hour:                "1d4h",
		72 * time.Hour:                "3d",
		72*time.Hour + 10*time.Minute: "3d",
		-time.Hour:                    "0m",
	}
	for d, want := range cases {
		if got := formatAge(d); got != want {
			t.Fatalf("formatAge(%v) = %q, want %q", d, got, want)
		}
	}
}

func TestMinAgeOnlyConfigRuleDoesNotShadowLabels(t *testing.T) {
	week := config.Duration{Duration: 7 * 24 * time.Hour}
	cfgRules, err := NewConfigRuleResolver([]config.RuleConfig{{Image: "valkey/valkey", MinAge: &week}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	chain := NewChainRuleResolver(cfgRules, NewLabelRuleResolver(nil))

	rule := chain.RuleFor(RuleQuery{
		Host:   imageref.DockerHubHost,
		Image:  "valkey/valkey",
		Labels: map[string]string{labelTrack: "digest"},
	})
	if rule == nil || rule.Track != RuleTrackDigest {
		t.Fatalf("rule = %+v, want label track: digest to survive a min_age-only config rule", rule)
	}
	if rule.MinAge == nil || *rule.MinAge != week.Duration {
		t.Fatalf("min_age not carried onto label rule: %+v", rule)
	}

	// No labels: the min_age-only rule itself applies.
	rule = chain.RuleFor(RuleQuery{Host: imageref.DockerHubHost, Image: "valkey/valkey"})
	if rule == nil || rule.MinAge == nil || rule.Include != nil || rule.Track != "" {
		t.Fatalf("rule = %+v, want min_age-only rule", rule)
	}
}

// More than minAgeProbes releases per min_age: each pass must get further down
// the list instead of re-checking the same newest five forever.
func TestMinAgeFrequentReleasesEventuallyQualify(t *testing.T) {
	const day = 24 * time.Hour
	for _, unknownCreated := range []bool{false, true} {
		reg := &agedRegistry{
			modeTestRegistry: modeTestRegistry{host: imageref.DockerHubHost, listTags: []string{"1.0.0"}},
			created:          map[string]time.Time{},
		}
		firstSeen := map[string]time.Time{}
		for d := 1; d <= 30; d++ { // 1.0.30 is 0.1 days old, 1.0.23 is 7.1
			tag := fmt.Sprintf("1.0.%d", d)
			reg.listTags = append(reg.listTags, tag)
			if unknownCreated {
				reg.created[tag] = epoch
				firstSeen["index.docker.io/org/app:"+tag] = daysAgo(30.1 - float64(d))
			} else {
				reg.created[tag] = daysAgo(30.1 - float64(d))
			}
		}
		eng := newMinAgeEngine(t, reg, 7*day, nil, "")
		eng.provider = &fleetProvider{containers: []model.Container{{Name: "app", ImageRef: "org/app:1.0.0"}}}
		eng.SetFirstSeen(firstSeen) // as loaded from state after a restart
		eng.setRecordFirstSeen(true)

		run := func() ([]model.UpdateAvailable, int) {
			reg.createdCalls = nil
			found, _, _, err := eng.RunOnce(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			return found, len(reg.createdCalls)
		}
		if found, n := run(); len(found) != 0 || n != minAgeProbes {
			t.Fatalf("unknown=%v pass 1: found=%v lookups=%d, want pending after %d", unknownCreated, found, n, minAgeProbes)
		}
		// 1.0.25, 1.0.24, 1.0.23: the last one is old enough.
		if found, n := run(); len(found) != 1 || found[0].LatestTag != "1.0.23" || n != 3 {
			t.Fatalf("unknown=%v pass 2: found=%+v lookups=%d, want 1.0.23 after 3", unknownCreated, found, n)
		}
		// Steady state: only the matured candidate is verified again.
		if found, n := run(); len(found) != 1 || found[0].LatestTag != "1.0.23" || n != 1 {
			t.Fatalf("unknown=%v pass 3: found=%+v lookups=%d, want 1.0.23 after 1", unknownCreated, found, n)
		}
		if len(eng.youngCreated) != 7 {
			t.Fatalf("unknown=%v young cache = %d entries, want 7", unknownCreated, len(eng.youngCreated))
		}
	}
}

// A tag re-pushed while its old build time was cached is judged by the new one.
func TestMinAgeRepushedTagIsCheckedAgain(t *testing.T) {
	reg := &agedRegistry{
		modeTestRegistry: modeTestRegistry{host: imageref.DockerHubHost, listTags: []string{"1.0.0", "1.2.0"}},
		created:          map[string]time.Time{"1.2.0": daysAgo(1)},
	}
	eng := newMinAgeEngine(t, reg, 3*24*time.Hour, nil, "")
	if res := checkOne(t, eng, "org/app:1.0.0"); res.Status != statusPending {
		t.Fatalf("status = %s, want pending", res.Status)
	}
	later := minAgeNow.Add(2*24*time.Hour + time.Hour)
	eng.now = func() time.Time { return later }
	reg.created["1.2.0"] = later.Add(-time.Hour)
	if res := checkOne(t, eng, "org/app:1.0.0"); res.Status != statusPending {
		t.Fatalf("re-pushed: status = %s, want pending", res.Status)
	}
}
