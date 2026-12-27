package oci

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/types"
)

type blob struct {
	body      []byte
	mediaType string
}

func sha(b []byte) string {
	s := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(s[:])
}

// imageFixture returns config + manifest blobs for an image built at created.
func imageFixture(created string) (cfg, manifest blob) {
	return versionedImageFixture(created, "")
}

// versionedImageFixture also sets the org.opencontainers.image.version label.
func versionedImageFixture(created, version string) (cfg, manifest blob) {
	return layeredImageFixture(created, version)
}

// layeredImageFixture also sets rootfs.diff_ids.
func layeredImageFixture(created, version string, diffIDs ...string) (cfg, manifest blob) {
	ids := "[]"
	if len(diffIDs) > 0 {
		ids = `["` + strings.Join(diffIDs, `","`) + `"]`
	}
	config := "{}"
	if version != "" {
		config = fmt.Sprintf(`{"Labels":{"org.opencontainers.image.version":%q}}`, version)
	}
	cfg = blob{
		body:      []byte(fmt.Sprintf(`{"architecture":"amd64","os":"linux","created":%q,"rootfs":{"type":"layers","diff_ids":%s},"config":%s}`, created, ids, config)),
		mediaType: "application/vnd.oci.image.config.v1+json",
	}
	manifest = blob{
		body: []byte(fmt.Sprintf(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json","config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":%q,"size":%d},"layers":[]}`,
			sha(cfg.body), len(cfg.body))),
		mediaType: "application/vnd.oci.image.manifest.v1+json",
	}
	return cfg, manifest
}

// registryFixture serves manifests (by tag or digest) and blobs (by digest) for repo.
func registryFixture(t *testing.T, repo string, manifests map[string]blob, blobs map[string]blob) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v2/" {
			return
		}
		serve := func(b blob, ok bool) {
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", b.mediaType)
			w.Header().Set("Content-Length", strconv.Itoa(len(b.body)))
			w.Header().Set("Docker-Content-Digest", sha(b.body))
			_, _ = w.Write(b.body)
		}
		switch {
		case strings.HasPrefix(r.URL.Path, "/v2/"+repo+"/manifests/"):
			b, ok := manifests[strings.TrimPrefix(r.URL.Path, "/v2/"+repo+"/manifests/")]
			serve(b, ok)
		case strings.HasPrefix(r.URL.Path, "/v2/"+repo+"/blobs/"):
			b, ok := blobs[strings.TrimPrefix(r.URL.Path, "/v2/"+repo+"/blobs/")]
			serve(b, ok)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestImageInfoSingleManifest(t *testing.T) {
	cfg, man := versionedImageFixture("2026-09-20T10:00:00Z", "2.4.0")
	srv := registryFixture(t, "org/app",
		map[string]blob{"1.2.0": man},
		map[string]blob{sha(cfg.body): cfg})

	got, err := testRegistry(t, strings.TrimPrefix(srv.URL, "http://")).ImageInfo(context.Background(), "org/app", "1.2.0")
	if err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2026, 9, 20, 10, 0, 0, 0, time.UTC); !got.Created.Equal(want) {
		t.Fatalf("created = %v, want %v", got.Created, want)
	}
	if got.Version != "2.4.0" {
		t.Fatalf("version = %q, want 2.4.0", got.Version)
	}
	if got.Digest != strings.TrimPrefix(sha(man.body), "sha256:") {
		t.Fatalf("digest = %q, want manifest digest", got.Digest)
	}
	if got.Index {
		t.Fatal("single manifest reported as index")
	}
}

func TestImageInfoWithoutVersionLabel(t *testing.T) {
	cfg, man := imageFixture("2026-09-20T10:00:00Z")
	srv := registryFixture(t, "org/app",
		map[string]blob{"latest": man},
		map[string]blob{sha(cfg.body): cfg})

	got, err := testRegistry(t, strings.TrimPrefix(srv.URL, "http://")).ImageInfo(context.Background(), "org/app", "latest")
	if err != nil || got.Version != "" || got.Created.IsZero() {
		t.Fatalf("got %+v, %v; want created and empty version", got, err)
	}
}

func TestImageInfoIndexPicksOwnPlatformNotAttestation(t *testing.T) {
	otherArch := "s390x"
	if runtime.GOARCH == otherArch {
		otherArch = "ppc64le"
	}
	layerA, layerB := sha([]byte("layer-a")), sha([]byte("layer-b"))
	cfgOwn, manOwn := layeredImageFixture("2026-09-21T00:00:00Z", "3.0.1", layerA, layerB)
	cfgOther, manOther := layeredImageFixture("2020-01-01T00:00:00Z", "", sha([]byte("other")))
	cfgAtt, manAtt := imageFixture("2019-01-01T00:00:00Z")

	child := func(m blob, os, arch string) string {
		return fmt.Sprintf(`{"mediaType":%q,"digest":%q,"size":%d,"platform":{"os":%q,"architecture":%q}}`,
			m.mediaType, sha(m.body), len(m.body), os, arch)
	}
	// Order: attestation, other arch, own arch — own must win.
	index := blob{
		body: []byte(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.index.v1+json","manifests":[` +
			child(manAtt, "unknown", "unknown") + "," +
			child(manOther, "linux", otherArch) + "," +
			child(manOwn, runtime.GOOS, runtime.GOARCH) + `]}`),
		mediaType: "application/vnd.oci.image.index.v1+json",
	}
	srv := registryFixture(t, "org/app",
		map[string]blob{
			"latest": index, sha(manOwn.body): manOwn, sha(manOther.body): manOther, sha(manAtt.body): manAtt,
		},
		map[string]blob{sha(cfgOwn.body): cfgOwn, sha(cfgOther.body): cfgOther, sha(cfgAtt.body): cfgAtt})

	got, err := testRegistry(t, strings.TrimPrefix(srv.URL, "http://")).ImageInfo(context.Background(), "org/app", "latest")
	if err != nil {
		t.Fatal(err)
	}
	if got.Created.Year() != 2026 || got.Version != "3.0.1" {
		t.Fatalf("info = %+v, want own-platform image (2026, 3.0.1)", got)
	}
	if !got.Index || len(got.DiffIDs) != 2 || got.DiffIDs[0] != layerA || got.DiffIDs[1] != layerB {
		t.Fatalf("index=%v diff_ids=%v, want own-platform layers %s %s", got.Index, got.DiffIDs, layerA, layerB)
	}
	// Digest is the index (what TagDigest returns), not the platform child.
	if got.Digest != strings.TrimPrefix(sha(index.body), "sha256:") {
		t.Fatalf("digest = %q, want index digest", got.Digest)
	}
}

func TestPickPlatformChildFallsBackToFirstRealPlatform(t *testing.T) {
	img := types.OCIManifestSchema1
	children := []v1.Descriptor{
		{MediaType: img, Digest: v1.Hash{Algorithm: "sha256", Hex: "a"}, Platform: &v1.Platform{OS: "unknown", Architecture: "unknown"}},
		{MediaType: img, Digest: v1.Hash{Algorithm: "sha256", Hex: "b"}, Platform: &v1.Platform{OS: "linux", Architecture: "riscv64"}},
		{MediaType: img, Digest: v1.Hash{Algorithm: "sha256", Hex: "c"}, Platform: &v1.Platform{OS: "linux", Architecture: "mips"}},
	}
	got, ok := pickPlatformChild(children, "linux", "amd64")
	if !ok || got.Digest.Hex != "b" {
		t.Fatalf("got %v ok=%v, want first real platform (b)", got.Digest, ok)
	}
	if _, ok := pickPlatformChild(children[:1], "linux", "amd64"); ok {
		t.Fatal("attestation-only index must not yield a child")
	}
}

func TestRegistryRequestsCarryUserAgent(t *testing.T) {
	var uas []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		uas = append(uas, r.Header.Get("User-Agent"))
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)
	_, _ = testRegistry(t, strings.TrimPrefix(srv.URL, "http://")).TagDigest(context.Background(), "org/app", "latest")
	if len(uas) == 0 {
		t.Fatal("no request")
	}
	for _, ua := range uas {
		if !strings.HasPrefix(ua, "versentry/") {
			t.Fatalf("User-Agent = %q, want versentry/<version> first", ua)
		}
	}
}

func TestImageInfoNotFound(t *testing.T) {
	srv := registryFixture(t, "org/app", map[string]blob{}, map[string]blob{})
	_, err := testRegistry(t, strings.TrimPrefix(srv.URL, "http://")).ImageInfo(context.Background(), "org/app", "nope")
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestVersionContradicted(t *testing.T) {
	cases := []struct {
		label, annotation string
		want              bool
	}{
		{"26.04", "9.0.9-resolute", true}, // mongo: label inherited from ubuntu
		{"26.04", "4.4.2", true},          // rabbitmq
		{"9.0", "9.0.9", true},            // a shorter label would hide patches
		{"9.0.9", "9.0.90", true},
		{"13.1.2", "13.1.2-resolute", false}, // mariadb
		{"v2.11.9", "2.11.9-alpine", false},  // caddy
		{"v3.8.3", "v3.8.3", false},          // traefik
		{"1.2.3-ls45", "1.2.3", false},
		{"1.2.3", "", false},
		{"", "1.2.3", false},
		{"1.2.3", "latest", false},
		{"1.2.3", "v", false},
	}
	for _, tc := range cases {
		if got := versionContradicted(tc.label, tc.annotation); got != tc.want {
			t.Errorf("versionContradicted(%q, %q) = %v, want %v", tc.label, tc.annotation, got, tc.want)
		}
	}
}

func TestImageInfoInheritedVersionLabel(t *testing.T) {
	for annotation, want := range map[string]string{"9.0.9-resolute": "", "26.04-slim": "26.04"} {
		cfg, man := versionedImageFixture("2026-12-20T10:00:00Z", "26.04")
		man.body = []byte(strings.Replace(string(man.body), `"layers":[]`,
			fmt.Sprintf(`"layers":[],"annotations":{"org.opencontainers.image.version":%q}`, annotation), 1))
		srv := registryFixture(t, "org/app",
			map[string]blob{"latest": man},
			map[string]blob{sha(cfg.body): cfg})

		got, err := testRegistry(t, strings.TrimPrefix(srv.URL, "http://")).ImageInfo(context.Background(), "org/app", "latest")
		if err != nil || got.Version != want || got.VersionUntrusted != (want == "") {
			t.Errorf("annotation %q: got %+v, %v; want version %q", annotation, got, err, want)
		}
	}
}
