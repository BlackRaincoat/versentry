package format

import "github.com/BlackRaincoat/versentry/internal/model"

// DigestPart is one message of a split digest.
type DigestPart struct {
	Text   string
	Events []model.UpdateAvailable
}

// SplitDigest renders events as one digest, or as several complete digests
// (each with its own header and count) when one would not fit the service's
// message limit. It splits only between updates, so markup is never cut. A
// single update that does not fit (a custom template) is returned as is.
// fits gets the rendered text and the number of updates in it.
func SplitDigest(
	events []model.UpdateAvailable,
	render func([]model.UpdateAvailable) (string, error),
	fits func(text string, count int) bool,
) ([]DigestPart, error) {
	var out []DigestPart
	for len(events) > 0 {
		text, err := render(events)
		if err != nil {
			return nil, err
		}
		size := len(events)
		if !fits(text, size) {
			// Grow from one update to the largest prefix that fits.
			size = 1
			if text, err = render(events[:1]); err != nil {
				return nil, err
			}
			for size < len(events) {
				next, err := render(events[:size+1])
				if err != nil {
					return nil, err
				}
				if !fits(next, size+1) {
					break
				}
				size, text = size+1, next
			}
		}
		out = append(out, DigestPart{Text: text, Events: events[:size]})
		events = events[size:]
	}
	return out, nil
}
