package registry

import (
	"context"
	"errors"
	"fmt"
	"time"
)

var (
	// ErrNotFound is returned when a repository does not exist in the registry.
	ErrNotFound = errors.New("registry: repository not found")
	// ErrUnauthorized is returned when registry access is denied.
	ErrUnauthorized = errors.New("registry: unauthorized")
)

// Registry resolves tag digests and lists tags for a single registry host.
type Registry interface {
	Host() string
	TagDigest(ctx context.Context, repo, tag string) (digest string, err error)
	ListTags(ctx context.Context, repo string) ([]string, error)
}

// ImageInfo describes the image behind a tag, read from its config blob.
type ImageInfo struct {
	// Digest is the tag's top-level manifest digest (index for multi-arch),
	// hex without "sha256:" — the same value TagDigest returns.
	Digest string
	// Created is the config blob "created"; zero when the image has none.
	Created time.Time
	// Version is the org.opencontainers.image.version label; empty when unset
	// or when VersionUntrusted.
	Version string
	// VersionUntrusted: the manifest's version annotation contradicts the label,
	// so the label is not this software's version — usually inherited from the
	// base image (mongo carries Ubuntu's "26.04"). The running image's label
	// must not be used either.
	VersionUntrusted bool
	// Index: the tag is a multi-arch index; Created/Version/DiffIDs then come
	// from the child for this process's platform (versentry runs on the host).
	Index bool
	// DiffIDs is the config blob rootfs.diff_ids ("sha256:…"), the same values
	// Docker reports as RootFS.Layers for a local image.
	DiffIDs []string
	// Env and Labels are the image config as published (version_from).
	Env    []string
	Labels map[string]string
}

// ImageInfoReader is optionally implemented by registries that can read an
// image's config blob. Used by min_age (Created) and to describe digest
// updates in notifications (Version, Created).
type ImageInfoReader interface {
	ImageInfo(ctx context.Context, repo, tag string) (ImageInfo, error)
}

// Factory constructs a Registry from plugin-specific configuration.
type Factory func(cfg map[string]any) (Registry, error)

var factories = map[string]Factory{}

// Register adds a Registry factory. Called from plugin init() functions.
func Register(name string, factory Factory) {
	factories[name] = factory
}

// New instantiates a Registry by registered name.
func New(name string, cfg map[string]any) (Registry, error) {
	factory, ok := factories[name]
	if !ok {
		return nil, fmt.Errorf("unknown registry %q", name)
	}
	return factory(cfg)
}
