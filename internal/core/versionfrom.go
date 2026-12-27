package core

import (
	"context"
	"log/slog"
	"strings"

	"github.com/BlackRaincoat/versentry/internal/model"
	"github.com/BlackRaincoat/versentry/internal/provider"
	"github.com/BlackRaincoat/versentry/internal/registry"
)

// version_from: many images (nginx, postgres, redis, mongo) keep their version
// only in an env variable. The variable is always named by the user: images
// also carry versions of their tools (GOSU_VERSION, NODE_VERSION), so guessing
// one could report or hide the wrong thing. Both sides are read from image
// config, never from the container's environment, which may override it.

func ruleVersionFrom(rule *Rule) string {
	if rule == nil {
		return ""
	}
	return rule.VersionFrom
}

// configVersion reads source ("env:NAME" / "label:KEY") from an image config;
// "" when missing or not a plain version string.
func configVersion(source string, env []string, labels map[string]string) string {
	if key, ok := strings.CutPrefix(source, "label:"); ok {
		return cleanVersion(labels[key])
	}
	name := strings.TrimPrefix(source, "env:") + "="
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, name); ok {
			return cleanVersion(v)
		}
	}
	return ""
}

// publishedVersion is the version of the new image; "" when unknown.
func publishedVersion(info registry.ImageInfo, versionFrom string) string {
	if versionFrom == "" {
		return cleanVersion(info.Version)
	}
	return configVersion(versionFrom, info.Env, info.Labels)
}

// runningVersion is the version of the image the container runs; "" when
// unknown. No registry request.
func (e *Engine) runningVersion(ctx context.Context, c model.Container, versionFrom string) string {
	if versionFrom == "" {
		return cleanVersion(c.Labels[ociVersionLabel])
	}
	img, ok := e.localImage(ctx, c)
	if !ok {
		return ""
	}
	v := configVersion(versionFrom, img.Env, img.Labels)
	if v == "" {
		e.logOnce(slog.LevelWarn, "version-from|"+c.Name+"|"+versionFrom,
			"version_from: no usable version in the running image",
			"container", c.Name, "image", c.ImageRef, "version_from", versionFrom)
	}
	return v
}

// localImage reports the image the container runs; false when the provider
// cannot tell.
func (e *Engine) localImage(ctx context.Context, c model.Container) (provider.LocalImage, bool) {
	reader, ok := e.provider.(provider.LocalImageReader)
	if !ok {
		return provider.LocalImage{}, false
	}
	if d := e.timeouts.Provider.Duration; d > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, d)
		defer cancel()
	}
	img, err := reader.LocalImage(ctx, c)
	if err != nil {
		return provider.LocalImage{}, false
	}
	return img, true
}
