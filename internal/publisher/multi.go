package publisher

import (
	"context"
	"errors"
	"sync"
	"time"
)

const defaultPerChannelTimeout = 8 * time.Second

// MultiPublisher fans out read-only events concurrently to every configured
// notification channel, each bounded by its own independent timeout so one slow
// channel cannot starve delivery to others.
type MultiPublisher struct {
	pubs           []Publisher
	channelTimeout time.Duration
}

// NewMultiPublisher constructs a MultiPublisher, skipping nil entries.
func NewMultiPublisher(pubs ...Publisher) *MultiPublisher {
	filtered := make([]Publisher, 0, len(pubs))
	for _, p := range pubs {
		if p != nil {
			filtered = append(filtered, p)
		}
	}
	return &MultiPublisher{
		pubs:           filtered,
		channelTimeout: defaultPerChannelTimeout,
	}
}

// Len reports how many active downstream publishers are registered.
func (m *MultiPublisher) Len() int {
	return len(m.pubs)
}

// Publish dispatches evt concurrently to every registered publisher and joins any errors.
func (m *MultiPublisher) Publish(ctx context.Context, evt Event) error {
	if len(m.pubs) == 0 {
		return nil
	}
	timeout := m.channelTimeout
	if timeout <= 0 {
		timeout = defaultPerChannelTimeout
	}
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		errs []error
	)
	for _, p := range m.pubs {
		p := p
		wg.Add(1)
		go func() {
			defer wg.Done()
			pctx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			if err := p.Publish(pctx, evt); err != nil {
				mu.Lock()
				errs = append(errs, err)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	return errors.Join(errs...)
}
