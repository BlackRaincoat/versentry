package core

import (
	"context"
	"time"

	"github.com/BlackRaincoat/versentry/internal/core/registrypass"
	"github.com/BlackRaincoat/versentry/internal/imageref"
	"github.com/BlackRaincoat/versentry/internal/model"
	"github.com/BlackRaincoat/versentry/internal/registry"
	"github.com/Masterminds/semver/v3"
)

// sameMajorCandidate returns the best tag newer than the running one within
// its major line, reported next to a cross-major update: postgres:16.4 with
// 18.1 out also learns about 16.6 ("16.4 → 18.1 (major), in 16.x: 16.6").
//
// Same selector and include/exclude-filtered tags as the main update, and the
// same min_age gate (pickAgedCandidate); a too-young line or a failed age
// lookup just omits it — the main update is unaffected. Empty when nothing
// newer exists in the line, or the running tag is a bare major (postgres:16
// already floats over its own line). Semver path only.
func (e *Engine) sameMajorCandidate(
	ctx context.Context,
	c model.Container,
	parsed imageref.Parsed,
	reg registry.Registry,
	pass *registrypass.Pass,
	minAge time.Duration,
	selector TagSelector,
	current *semver.Version,
	tags []string,
) string {
	if isBareIntegerTag(parsed.Tag) {
		return ""
	}
	line := make([]string, 0, len(tags))
	for _, t := range tags {
		if v, err := semver.NewVersion(t); err == nil && v.Major() == current.Major() {
			line = append(line, t)
		}
	}
	pick := func(remaining []string) (string, bool) {
		t, v, ok := selector.Select(current, remaining)
		return t, ok && v.GreaterThan(current)
	}
	tag, ok := pick(line)
	if !ok {
		return ""
	}
	if minAge <= 0 {
		return tag
	}

	gated, pend, err := e.pickAgedCandidate(ctx, pass, reg, parsed, minAge, line, pick, sameSemverVersion)
	if err != nil || pend != nil {
		e.log.Debug("same-major candidate omitted",
			"container", c.Name, "image", c.ImageRef, "line_newest", tag, "pending", pend != nil, "error", err)
		return ""
	}
	return gated
}
