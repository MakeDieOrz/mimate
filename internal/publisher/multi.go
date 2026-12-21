package publisher

import (
	"context"
	"errors"
)

// MultiPublisher fans out read-only events to every configured notification channel.
// Failures in one channel never prevent delivery to remaining channels.
type MultiPublisher struct {
	pubs []Publisher
}

// NewMultiPublisher constructs a MultiPublisher, skipping nil entries.
func NewMultiPublisher(pubs ...Publisher) *MultiPublisher {
	filtered := make([]Publisher, 0, len(pubs))
	for _, p := range pubs {
		if p != nil {
			filtered = append(filtered, p)
		}
	}
	return &MultiPublisher{pubs: filtered}
}

// Len reports how many active downstream publishers are registered.
func (m *MultiPublisher) Len() int {
	return len(m.pubs)
}

// Publish dispatches evt to every registered publisher and joins any errors.
func (m *MultiPublisher) Publish(ctx context.Context, evt Event) error {
	var errs []error
	for _, p := range m.pubs {
		if err := p.Publish(ctx, evt); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
