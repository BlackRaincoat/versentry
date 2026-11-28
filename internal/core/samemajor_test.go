package core

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/BlackRaincoat/versentry/internal/config"
	"github.com/BlackRaincoat/versentry/internal/imageref"
)

func sameMajorRegistry(created map[string]time.Time) *agedRegistry {
	return &agedRegistry{
		modeTestRegistry: modeTestRegistry{host: imageref.DockerHubHost,
			listTags: []string{"16.4", "16.5", "16.6", "17.0", "18.0", "18.1", "16"}},
		created: created,
	}
}

func TestSameMajorCandidate(t *testing.T) {
	cases := []struct {
		name, image string
		rules       []config.RuleConfig
		wantLatest  string
		wantSame    string
	}{
		{"major update also offers the line's newest", "org/app:16.4", nil, "18.1", "16.6"},
		{"already newest in the line", "org/app:16.6", nil, "18.1", ""},
		{"bare major floats over its line", "org/app:16", nil, "18.1", ""},
		{"include pins the line: plain minor update", "org/app:16.4", []config.RuleConfig{{Image: "org/app", Include: `^16\.`}}, "16.6", ""},
		{"exclude applies to the line too", "org/app:16.4", []config.RuleConfig{{Image: "org/app", Exclude: `^16\.6$`}}, "18.1", "16.5"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := checkOne(t, newMinAgeEngine(t, sameMajorRegistry(nil), 0, tc.rules, ""), tc.image)
			if res.Update == nil {
				t.Fatalf("no update: %+v", res)
			}
			if res.Update.LatestTag != tc.wantLatest || res.Update.SameMajorTag != tc.wantSame {
				t.Fatalf("latest=%q same=%q; want %q, %q", res.Update.LatestTag, res.Update.SameMajorTag, tc.wantLatest, tc.wantSame)
			}
		})
	}
}

func TestSameMajorCandidateMinAge(t *testing.T) {
	week := 7 * 24 * time.Hour
	t.Run("too young: older one in the line", func(t *testing.T) {
		reg := sameMajorRegistry(map[string]time.Time{"18.1": daysAgo(30), "16.6": daysAgo(1), "16.5": daysAgo(20)})
		res := checkOne(t, newMinAgeEngine(t, reg, week, nil, ""), "org/app:16.4")
		if res.Update == nil || res.Update.LatestTag != "18.1" || res.Update.SameMajorTag != "16.5" {
			t.Fatalf("update = %+v, want 18.1 with 16.5", res.Update)
		}
	})
	t.Run("whole line young: omitted, main update kept", func(t *testing.T) {
		reg := sameMajorRegistry(map[string]time.Time{"18.1": daysAgo(30), "16.6": daysAgo(1), "16.5": daysAgo(2)})
		res := checkOne(t, newMinAgeEngine(t, reg, week, nil, ""), "org/app:16.4")
		if res.Update == nil || res.Update.LatestTag != "18.1" || res.Update.SameMajorTag != "" {
			t.Fatalf("update = %+v, want 18.1 without same-major", res.Update)
		}
	})
}

func TestSameMajorTagInCheckedLog(t *testing.T) {
	var buf bytes.Buffer
	eng := newMinAgeEngine(t, sameMajorRegistry(nil), 0, nil, "")
	eng.log = slog.New(slog.NewTextHandler(&buf, nil))

	eng.logContainerResult(checkOne(t, eng, "org/app:16.4"))
	if got := buf.String(); !strings.Contains(got, "latest=18.1 same_major=16.6") {
		t.Fatalf("log = %s", got)
	}

	buf.Reset()
	eng.logContainerResult(checkOne(t, eng, "org/app:16.6")) // nothing newer in the line
	if got := buf.String(); strings.Contains(got, "same_major") {
		t.Fatalf("same_major must be absent: %s", got)
	}
}
