package core

import (
	"strings"
	"time"
)

// First-seen clock for min_age: an image with no usable build
// timestamp (zeroed / pre-1980 created — ko, nix, distroless, reproducible
// builds — or a bogus future one) is aged from the first pass that saw it as a
// candidate. Keys: "host/repo:tag" (semver / numeric candidate) or
// "host/repo@<hex digest>" (moved digest tag, so a rebuild restarts the clock).
//
// Only passes that write state (scheduled / SIGUSR1) start a clock. check and
// SIGUSR2 read existing ones but never record: without a record the image is
// not delayed, as before.

// SetFirstSeen seeds the clocks (from the state file at run start).
func (e *Engine) SetFirstSeen(m map[string]time.Time) {
	e.firstSeen = make(map[string]time.Time, len(m))
	for k, v := range m {
		if !v.IsZero() {
			e.firstSeen[k] = v
		}
	}
}

// FirstSeen returns a copy of the clocks (to persist in the state file).
func (e *Engine) FirstSeen() map[string]time.Time {
	out := make(map[string]time.Time, len(e.firstSeen))
	for k, v := range e.firstSeen {
		out[k] = v
	}
	return out
}

// setRecordFirstSeen: whether the next RunOnce may start clocks and prune them.
func (e *Engine) setRecordFirstSeen(record bool) {
	e.recordFirstSeen = record
}

// firstSeenAge reports how long ago key was first seen. known=false when there
// is no clock and this pass may not start one.
func (e *Engine) firstSeenAge(key string) (time.Duration, bool) {
	now := e.now()
	first, ok := e.firstSeen[key]
	if !ok {
		if !e.recordFirstSeen {
			return 0, false
		}
		first = now
		e.firstSeen[key] = first
	}
	e.firstSeenUsed[key] = struct{}{}
	age := now.Sub(first)
	if age < 0 {
		age = 0
	}
	return age, true
}

// pruneFirstSeen drops clocks no candidate used in this pass, except for
// images whose check was skipped (registry error / rate limit) or whose
// candidate walk stopped early (minAgeProbes): neither a Hub 429 nor the first
// passes after a restart may drop a running clock. Images that left the fleet, upgraded containers
// and superseded candidates are dropped.
func (e *Engine) pruneFirstSeen(skippedRepos map[string]struct{}) {
	for k := range e.firstSeen {
		if _, ok := e.firstSeenUsed[k]; ok {
			continue
		}
		if _, ok := skippedRepos[firstSeenRepo(k)]; ok {
			continue
		}
		delete(e.firstSeen, k)
	}
}

// firstSeenRepo returns "host/repo" of a first-seen key.
func firstSeenRepo(key string) string {
	if i := strings.Index(key, "@"); i >= 0 {
		return key[:i]
	}
	// The tag separator is the last ':' after the last '/' (host:port keeps its ':').
	slash := strings.LastIndex(key, "/")
	if i := strings.LastIndex(key, ":"); i > slash {
		return key[:i]
	}
	return key
}

func firstSeenTagKey(host, repo, tag string) string {
	return host + "/" + repo + ":" + tag
}
