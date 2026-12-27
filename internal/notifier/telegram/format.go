package telegram

import (
	"bytes"
	"fmt"
	"strings"
	"text/template"

	"github.com/BlackRaincoat/versentry/internal/model"
	"github.com/BlackRaincoat/versentry/internal/notifier/format"
)

const (
	defaultItemTemplate   = format.DefaultItemTemplate
	defaultDigestTemplate = format.DefaultDigestTemplate
)

func compileTemplate(name, body string) (*template.Template, error) {
	return template.New(name).Option("missingkey=zero").Parse(body)
}

// maxMessageLen is the sendMessage text limit in UTF-16 units. Telegram counts
// after parsing markup, so measuring the raw text is on the safe side.
const maxMessageLen = 4096

// renderMessages renders events as one digest, or as several when one would
// exceed maxMessageLen (see format.SplitDigest).
func (n *Notifier) renderMessages(events []model.UpdateAvailable) ([]string, error) {
	parts, err := format.SplitDigest(events, n.renderDigest, func(text string, _ int) bool {
		return messageLen(text) <= maxMessageLen
	})
	if err != nil {
		return nil, err
	}
	texts := make([]string, len(parts))
	for i, p := range parts {
		texts[i] = p.Text
	}
	return texts, nil
}

func messageLen(s string) int {
	n := 0
	for _, r := range s {
		if r > 0xFFFF {
			n++ // surrogate pair
		}
		n++
	}
	return n
}

func (n *Notifier) renderDigest(events []model.UpdateAvailable) (string, error) {
	items := make([]string, 0, len(events))
	for _, event := range events {
		item, err := n.renderItem(event)
		if err != nil {
			return "", err
		}
		if item != "" {
			items = append(items, item)
		}
	}

	var buf bytes.Buffer
	instance := format.ItemFromEvent(n.instanceName, model.UpdateAvailable{}, true).Instance
	err := n.digestTmpl.Execute(&buf, format.DigestData{
		Instance: instance,
		Count:    len(events),
		Items:    strings.Join(items, ""),
	})
	if err != nil {
		return "", fmt.Errorf("execute digest_template: %w", err)
	}
	return strings.TrimRight(buf.String(), "\n"), nil
}

func (n *Notifier) renderItem(event model.UpdateAvailable) (string, error) {
	data := format.ItemFromEvent(n.instanceName, event, true)
	var buf bytes.Buffer
	if err := n.itemTmpl.Execute(&buf, data); err != nil {
		return "", fmt.Errorf("execute item_template: %w", err)
	}
	return buf.String(), nil
}
