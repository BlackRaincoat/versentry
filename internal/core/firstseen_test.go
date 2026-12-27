package core

import (
	"bytes"
	"context"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BlackRaincoat/versentry/internal/config"
	"github.com/BlackRaincoat/versentry/internal/imageref"
	"github.com/BlackRaincoat/versentry/internal/model"
	"github.com/BlackRaincoat/versentry/internal/state"
)

var epoch = time.Unix(0, 0) // ko / nix / distroless "created"

func TestMinAgeUnknownCreatedCountsFromFirstDetection(t *testing.T) {
	reg := &agedRegistry{
		modeTestRegistry: modeTestRegistry{host: imageref.DockerHubHost, listTags: []string{"1.0.0", "1.2.0"}},
		created:          map[string]time.Time{"1.2.0": epoch},
	}
	eng := newMinAgeEngine(t, reg, 3*24*time.Hour, nil, "")
	eng.setRecordFirstSeen(true)

	res := checkOne(t, eng, "org/app:1.0.0")
	if res.Status != statusPending || res.LatestTag != "1.2.0" {
		t.Fatalf("first pass: status=%s latest=%q, want pending 1.2.0", res.Status, res.LatestTag)
	}
	if !strings.Contains(res.Reason, "first seen 0m ago (no build timestamp)") ||
		!strings.Contains(res.Reason, "eligible 2026-10-04") {
		t.Fatalf("reason = %q", res.Reason)
	}
	key := "index.docker.io/org/app:1.2.0"
	if got := eng.FirstSeen()[key]; !got.Equal(minAgeNow) {
		t.Fatalf("first seen %s = %v, want %v (all: %v)", key, got, minAgeNow, eng.FirstSeen())
	}

	// Two days later: still pending, the clock is not restarted.
	eng.now = func() time.Time { return minAgeNow.Add(2 * 24 * time.Hour) }
	if res := checkOne(t, eng, "org/app:1.0.0"); res.Status != statusPending ||
		!strings.Contains(res.Reason, "first seen 2d ago") {
		t.Fatalf("day 2: status=%s reason=%q", res.Status, res.Reason)
	}

	// Past min_age: notified.
	eng.now = func() time.Time { return minAgeNow.Add(3*24*time.Hour + time.Minute) }
	if res := checkOne(t, eng, "org/app:1.0.0"); res.Status != statusUpdate || res.LatestTag != "1.2.0" {
		t.Fatalf("day 3: status=%s latest=%q, want update", res.Status, res.LatestTag)
	}
}

// check / SIGUSR2 never start a clock: without one the image is not delayed
// (pre-1.9 behavior), with one (from a scheduled pass) it is.
func TestMinAgeFirstSeenReadOnlyPass(t *testing.T) {
	reg := &agedRegistry{
		modeTestRegistry: modeTestRegistry{host: imageref.DockerHubHost, listTags: []string{"1.0.0", "1.2.0"}},
		created:          map[string]time.Time{"1.2.0": epoch},
	}
	eng := newMinAgeEngine(t, reg, 3*24*time.Hour, nil, "")

	if res := checkOne(t, eng, "org/app:1.0.0"); res.Status != statusUpdate {
		t.Fatalf("no clock: status=%s, want update", res.Status)
	}
	if n := len(eng.FirstSeen()); n != 0 {
		t.Fatalf("read-only pass recorded %d clocks", n)
	}

	eng.SetFirstSeen(map[string]time.Time{"index.docker.io/org/app:1.2.0": daysAgo(1)})
	if res := checkOne(t, eng, "org/app:1.0.0"); res.Status != statusPending {
		t.Fatalf("existing clock: status=%s, want pending", res.Status)
	}
}

func TestMinAgeFutureCreatedCountsFromFirstDetection(t *testing.T) {
	reg := &agedRegistry{
		modeTestRegistry: modeTestRegistry{host: imageref.DockerHubHost, listTags: []string{"1.0.0", "1.2.0"}},
		created:          map[string]time.Time{"1.2.0": time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)},
	}
	eng := newMinAgeEngine(t, reg, 3*24*time.Hour, nil, "")
	eng.setRecordFirstSeen(true)
	if res := checkOne(t, eng, "org/app:1.0.0"); res.Status != statusPending {
		t.Fatalf("status=%s, want pending (%s)", res.Status, res.Reason)
	}
}

// An older candidate first seen long ago qualifies while the newest is young.
func TestMinAgeFirstSeenFallsBackToOlderCandidate(t *testing.T) {
	reg := &agedRegistry{
		modeTestRegistry: modeTestRegistry{host: imageref.DockerHubHost, listTags: []string{"1.0.0", "1.1.0", "1.2.0"}},
		created:          map[string]time.Time{"1.1.0": epoch, "1.2.0": epoch},
	}
	eng := newMinAgeEngine(t, reg, 3*24*time.Hour, nil, "")
	eng.setRecordFirstSeen(true)
	eng.SetFirstSeen(map[string]time.Time{"index.docker.io/org/app:1.1.0": daysAgo(10)})
	if res := checkOne(t, eng, "org/app:1.0.0"); res.Status != statusUpdate || res.LatestTag != "1.1.0" {
		t.Fatalf("status=%s latest=%q, want update 1.1.0", res.Status, res.LatestTag)
	}
}

// Digest tags key the clock by the remote digest: a new rebuild restarts it.
func TestMinAgeFirstSeenDigestRestartsOnRebuild(t *testing.T) {
	reg := &agedRegistry{
		modeTestRegistry: modeTestRegistry{host: imageref.DockerHubHost, remoteDigest: "sha256:aaa"},
		created:          map[string]time.Time{"latest": epoch},
	}
	eng := newMinAgeEngine(t, reg, 3*24*time.Hour, nil, "sha256:local")
	eng.setRecordFirstSeen(true)
	eng.SetFirstSeen(map[string]time.Time{"index.docker.io/org/app@aaa": daysAgo(5)})

	if res := checkOne(t, eng, "org/app:latest"); res.Status != statusUpdate {
		t.Fatalf("old digest: status=%s (%s), want update", res.Status, res.Reason)
	}
	reg.remoteDigest = "sha256:bbb"
	if res := checkOne(t, eng, "org/app:latest"); res.Status != statusPending {
		t.Fatalf("new digest: status=%s (%s), want pending", res.Status, res.Reason)
	}
	if _, ok := eng.FirstSeen()["index.docker.io/org/app@bbb"]; !ok {
		t.Fatalf("no clock for the new digest: %v", eng.FirstSeen())
	}
}

func TestPruneFirstSeen(t *testing.T) {
	eng := NewEngine(&modeTestProvider{}, nil, config.Timeouts{}, slog.Default(), nil, nil)
	eng.SetFirstSeen(map[string]time.Time{
		"index.docker.io/org/used:1.2.0":        daysAgo(1),
		"index.docker.io/org/used:1.1.0":        daysAgo(9), // superseded candidate
		"index.docker.io/org/skipped:2.0.0":     daysAgo(1), // registry error this pass
		"registry.local:5000/team/app@sha256:x": daysAgo(1), // image left the fleet
		"registry.local:5000/team/kept:3":       daysAgo(1),
	})
	eng.firstSeenUsed = map[string]struct{}{"index.docker.io/org/used:1.2.0": {}}
	eng.pruneFirstSeen(map[string]struct{}{
		"index.docker.io/org/skipped":   {},
		"registry.local:5000/team/kept": {},
	})
	got := eng.FirstSeen()
	for _, k := range []string{"index.docker.io/org/used:1.2.0", "index.docker.io/org/skipped:2.0.0", "registry.local:5000/team/kept:3"} {
		if _, ok := got[k]; !ok {
			t.Errorf("%s pruned", k)
		}
	}
	if len(got) != 3 {
		t.Errorf("kept %v, want 3 keys", got)
	}
}

func TestFirstSeenRepo(t *testing.T) {
	for key, want := range map[string]string{
		"index.docker.io/library/redis:7.2":      "index.docker.io/library/redis",
		"registry.local:5000/team/app:1.0":       "registry.local:5000/team/app",
		"registry.local:5000/team/app@sha256:ab": "registry.local:5000/team/app",
		"registry.local:5000/team/app":           "registry.local:5000/team/app",
	} {
		if got := firstSeenRepo(key); got != want {
			t.Errorf("firstSeenRepo(%q) = %q, want %q", key, got, want)
		}
	}
}

// Scheduled passes persist the clock in the state file; a restart resumes it.
// check-mode passes (no state write) neither start nor save one.
func TestRunPassPersistsFirstSeen(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "state.json")
	log := slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
	newApp := func() (*App, *recordingNotifier) {
		reg := &agedRegistry{
			modeTestRegistry: modeTestRegistry{host: imageref.DockerHubHost, listTags: []string{"1.0.0", "1.2.0"}},
			created:          map[string]time.Time{"1.2.0": epoch},
		}
		prov := &fleetProvider{containers: []model.Container{{Name: "app", ImageRef: "org/app:1.0.0"}}}
		eng := NewEngine(prov, nil, config.Timeouts{
			Provider: config.Duration{Duration: time.Second},
			Registry: config.Duration{Duration: time.Second},
		}, log, nil, nil)
		eng.registries = append(eng.registries, reg)
		eng.SetMinAge(3 * 24 * time.Hour)
		eng.now = func() time.Time { return minAgeNow }
		rec := &recordingNotifier{}
		return &App{engine: eng, log: log, notifiers: []notifierSlot{{typ: "rec", n: rec}}}, rec
	}
	scheduled := passMode{suppress: true, updateState: true}
	check := passMode{}
	key := "index.docker.io/org/app:1.2.0"

	app, rec := newApp()
	if err := app.runPass(context.Background(), nil, check); err != nil {
		t.Fatal(err)
	}
	if len(rec.got) != 1 || len(app.engine.FirstSeen()) != 0 {
		t.Fatalf("check pass: sent=%d clocks=%v, want 1 sent, no clock", len(rec.got), app.engine.FirstSeen())
	}

	store := state.Load(statePath, log)
	if err := app.runPass(context.Background(), store, scheduled); err != nil {
		t.Fatal(err)
	}
	if len(rec.got) != 1 {
		t.Fatalf("scheduled pass sent %d batches, want pending (none new)", len(rec.got)-1)
	}
	if got := state.Load(statePath, log).FirstSeen()[key]; !got.Equal(minAgeNow) {
		t.Fatalf("persisted first seen = %v, want %v", got, minAgeNow)
	}

	// Restart three days later: the clock comes from the file, update is sent.
	app2, rec2 := newApp()
	store2 := state.Load(statePath, log)
	app2.engine.SetFirstSeen(store2.FirstSeen())
	app2.engine.now = func() time.Time { return minAgeNow.Add(3*24*time.Hour + time.Hour) }
	if err := app2.runPass(context.Background(), store2, scheduled); err != nil {
		t.Fatal(err)
	}
	if len(rec2.got) != 1 || rec2.got[0][0].LatestTag != "1.2.0" {
		t.Fatalf("after restart sent = %+v, want 1.2.0", rec2.got)
	}
}
