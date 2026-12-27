package core

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/BlackRaincoat/versentry/internal/core/registrypass"
	"github.com/BlackRaincoat/versentry/internal/imageref"
	"github.com/BlackRaincoat/versentry/internal/model"
	"github.com/BlackRaincoat/versentry/internal/registry"
	"github.com/Masterminds/semver/v3"
)

// minAgeProbes caps image-age lookups per container per pass. Each lookup is a
// manifest GET (one Docker Hub pull); newer-but-too-young candidates are
// skipped in favor of the next older one until an old enough one is found.
// Candidates known to be too young from an earlier pass (Engine.youngCreated)
// are skipped without a lookup, so each pass walks further down: with only the
// cap, an image releasing more than 5 versions per min_age pended forever.
const minAgeProbes = 5

// minCreatedYear: images built with a zeroed/epoch "created" (reproducible
// builds) carry no age; treat anything before this as unknown.
const minCreatedYear = 1980

// maxCreatedSkew: a "created" up to this far ahead of our clock is registry/build
// clock skew (age 0, brand new). Further ahead is a bogus timestamp: treating it
// as new would keep the update pending until that date (2099 = forever), so it
// counts as unknown, like a zeroed one.
const maxCreatedSkew = 24 * time.Hour

type pendingCandidate struct {
	tag           string
	age           time.Duration
	fromDetection bool // age counted from first detection (no build timestamp)
}

// effectiveMinAge is the config rule's min_age when set (0 = off), else global.
func (e *Engine) effectiveMinAge(rule *Rule) time.Duration {
	if rule != nil && rule.MinAge != nil {
		return *rule.MinAge
	}
	return e.minAge
}

// pickAgedCandidate returns the newest candidate at least minAge old.
// pick(remaining) must return the best tag strictly newer than the running one
// (false when none is left); same(a, b) reports equal versions so every spelling
// of a too-young version (8.3 / 8.3.0) is dropped together.
// An image without a usable build timestamp is aged from its first detection
// (firstseen.go); with no such clock (check / SIGUSR2 before any scheduled
// pass, registry without ImageCreatedReader) it counts as old enough.
// Returns pending (newest young candidate) when no probed candidate qualifies.
func (e *Engine) pickAgedCandidate(
	ctx context.Context,
	pass *registrypass.Pass,
	reg registry.Registry,
	parsed imageref.Parsed,
	minAge time.Duration,
	tags []string,
	pick func(remaining []string) (string, bool),
	same func(a, b string) bool,
) (string, *pendingCandidate, error) {
	remaining := tags
	var newestYoung *pendingCandidate
	repoKey := parsed.Host + "/" + parsed.Repo
	for probes := 0; ; {
		tag, ok := pick(remaining)
		if !ok {
			break
		}
		key := firstSeenTagKey(parsed.Host, parsed.Repo, tag)
		age, fromDetection, young := e.cachedYoung(key, parsed.Repo, tag, minAge)
		if !young {
			if probes >= minAgeProbes {
				e.unfinishedRepos[repoKey] = struct{}{}
				e.log.Debug("min_age: lookup cap reached, continuing next pass",
					"image", parsed.Repo, "cap", minAgeProbes, "next", tag)
				break
			}
			probes++
			var known bool
			var err error
			age, known, fromDetection, err = e.candidateAge(ctx, pass, reg, parsed, tag, key)
			if err != nil {
				e.unfinishedRepos[repoKey] = struct{}{}
				return "", nil, err
			}
			young = known && age < minAge
			if info, ok := pass.CachedImageInfo(parsed.Host, parsed.Repo, tag); ok && young {
				e.youngCreated[key] = info.Created
				e.youngUsed[key] = struct{}{}
			}
		}
		if !young {
			if newestYoung != nil {
				e.log.Debug("min_age: newer candidate too young, using older",
					"image", parsed.Repo,
					"skipped", newestYoung.tag,
					"skipped_age", formatAge(newestYoung.age),
					"selected", tag,
				)
			}
			return tag, nil, nil
		}
		if newestYoung == nil {
			newestYoung = &pendingCandidate{tag: tag, age: age, fromDetection: fromDetection}
		}
		remaining = withoutVersion(remaining, tag, same)
	}
	return "", newestYoung, nil
}

// cachedYoung reports whether an earlier lookup already proves key is younger
// than minAge now. Only that verdict comes from the cache: a candidate that has
// matured is looked up again before it is notified, so a tag re-pushed in the
// meantime is not reported on its old age.
func (e *Engine) cachedYoung(key, repo, tag string, minAge time.Duration) (age time.Duration, fromDetection, young bool) {
	created, ok := e.youngCreated[key]
	if !ok {
		return 0, false, false
	}
	age, known, fromDetection := e.ageOf(created, repo, tag, key)
	if !known || age >= minAge {
		return 0, false, false
	}
	e.youngUsed[key] = struct{}{}
	return age, fromDetection, true
}

// pruneYoungCreated keeps only entries used in the pass that just ran, plus
// those of images whose check or candidate walk did not finish.
func (e *Engine) pruneYoungCreated(skippedRepos map[string]struct{}) {
	for k := range e.youngCreated {
		if _, ok := e.youngUsed[k]; ok {
			continue
		}
		if _, ok := skippedRepos[firstSeenRepo(k)]; ok {
			continue
		}
		delete(e.youngCreated, k)
	}
}

// candidateAge reports how old repo:tag is. Without a usable build timestamp
// (zeroed / pre-1980 / far-future created) the age is counted from the first
// detection of firstSeenKey (fromDetection=true); known=false when there is no
// such clock either, or the registry has no ImageCreatedReader.
func (e *Engine) candidateAge(
	ctx context.Context,
	pass *registrypass.Pass,
	reg registry.Registry,
	parsed imageref.Parsed,
	tag string,
	firstSeenKey string,
) (age time.Duration, known, fromDetection bool, err error) {
	ageCtx, cancel := context.WithTimeout(ctx, e.timeouts.Registry.Duration)
	created, err := pass.ImageCreated(ageCtx, reg, parsed.Host, parsed.Repo, tag)
	cancel()
	if err != nil {
		return 0, false, false, err
	}
	age, known, fromDetection = e.ageOf(created, parsed.Repo, tag, firstSeenKey)
	return age, known, fromDetection, nil
}

// ageOf turns a build timestamp into an age (see candidateAge).
func (e *Engine) ageOf(created time.Time, repo, tag, firstSeenKey string) (age time.Duration, known, fromDetection bool) {
	now := e.now()
	switch {
	case created.IsZero() || created.Year() < minCreatedYear:
		e.logOnce(slog.LevelDebug,
			"min-age-unknown:"+firstSeenKey,
			"min_age: image has no build timestamp, age counted from first detection",
			"image", repo,
			"tag", tag,
		)
	case created.After(now.Add(maxCreatedSkew)):
		e.logOnce(slog.LevelDebug,
			"min-age-future:"+firstSeenKey,
			"min_age: image build timestamp is in the future, age counted from first detection",
			"image", repo,
			"tag", tag,
			"created", created.UTC().Format(time.RFC3339),
		)
	default:
		age = now.Sub(created)
		if age < 0 {
			age = 0 // small clock skew between the build host and ours: brand new
		}
		return age, true, false
	}
	age, known = e.firstSeenAge(firstSeenKey)
	return age, known, known
}

func (e *Engine) pendingResult(c model.Container, currentTag string, p *pendingCandidate, minAge time.Duration) containerResult {
	return containerResult{
		Container:  c,
		Status:     statusPending,
		CurrentTag: currentTag,
		LatestTag:  p.tag,
		ImageRef:   c.ImageRef,
		// eligible: when the candidate reaches min_age; it is notified at the
		// first check after that (process time zone, like log timestamps).
		Reason: fmt.Sprintf("%s %s, min_age %s, eligible %s",
			p.tag, p.ageText(), formatAge(minAge),
			e.now().Add(minAge-p.age).Format("2006-01-02 15:04")),
	}
}

func (p *pendingCandidate) ageText() string {
	if p.fromDetection {
		return "first seen " + formatAge(p.age) + " ago (no build timestamp)"
	}
	return "is " + formatAge(p.age) + " old"
}

func withoutVersion(tags []string, drop string, same func(a, b string) bool) []string {
	out := make([]string, 0, len(tags))
	for _, t := range tags {
		if !same(t, drop) {
			out = append(out, t)
		}
	}
	return out
}

func sameSemverVersion(a, b string) bool {
	va, errA := semver.NewVersion(a)
	vb, errB := semver.NewVersion(b)
	if errA != nil || errB != nil {
		return a == b
	}
	return va.Equal(vb)
}

func sameNumericVersion(a, b string) bool {
	va, okA := parseNumericVersion(a)
	vb, okB := parseNumericVersion(b)
	if !okA || !okB {
		return a == b
	}
	return compareNumeric(va, vb) == 0
}

// formatAge renders a duration as days/hours/minutes (3d, 1d4h, 5h20m, 0m).
func formatAge(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	d = d.Round(time.Minute)
	days := int(d / (24 * time.Hour))
	d -= time.Duration(days) * 24 * time.Hour
	hours := int(d / time.Hour)
	d -= time.Duration(hours) * time.Hour
	mins := int(d / time.Minute)

	out := ""
	if days > 0 {
		out += fmt.Sprintf("%dd", days)
	}
	if hours > 0 {
		out += fmt.Sprintf("%dh", hours)
	}
	if mins > 0 && days == 0 {
		out += fmt.Sprintf("%dm", mins)
	}
	if out == "" {
		out = "0m"
	}
	return out
}
