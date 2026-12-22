package area

import (
	"context"
	"sync"
	"time"

	"github.com/base698/amythest/internal/strand"
)

// IDs are server-generated per request. Subscribe before reading so a commit
// racing the first read cannot be missed. The catalog stays authoritative
// across process restarts, aliases and replies collected while disconnected.
type requestEvents struct {
	mu      sync.Mutex
	waiting map[string]map[chan struct{}]struct{}
}

func (e *requestEvents) subscribe(id string) (<-chan struct{}, func()) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.waiting == nil {
		e.waiting = make(map[string]map[chan struct{}]struct{})
	}
	if e.waiting[id] == nil {
		e.waiting[id] = make(map[chan struct{}]struct{})
	}
	ch := make(chan struct{})
	e.waiting[id][ch] = struct{}{}
	return ch, func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		delete(e.waiting[id], ch)
		if len(e.waiting[id]) == 0 {
			delete(e.waiting, id)
		}
	}
}

func (e *requestEvents) notify(id string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for ch := range e.waiting[id] {
		close(ch)
	}
	delete(e.waiting, id)
}

// Request returns the exact archived or current question, never a replacement.
func (b *Bead) Request(id string) *strand.AreaRequest {
	if b != nil {
		for i := range b.Requests {
			if b.Requests[i].ID == id {
				return &b.Requests[i]
			}
		}
	}
	return nil
}

// WatchRequest returns after the requested transition, or at the next
// revalidation interval. No store lock is held while a reviewer is thinking.
func (c *Catalog) WatchRequest(ctx context.Context, bead, request string, receipt bool) (View, error) {
	if bead == "" || request == "" || len(request) > 128 {
		return View{}, invalid("missing or invalid request ID")
	}
	changed, stop := c.events.subscribe(request)
	defer stop()
	v, err := c.Read()
	if err != nil {
		return View{}, err
	}
	q := v.Find(bead).Request(request)
	if q == nil {
		return View{}, invalid("request not found on this bead")
	}
	wait := q.State == "pending"
	if receipt {
		wait = (q.State == "approved" || q.State == "changes") && q.ReceivedAt == ""
	}
	if !wait {
		return v, nil
	}
	v = View{}
	select {
	case <-ctx.Done():
		return View{}, ctx.Err()
	case <-changed:
	case <-time.After(20 * time.Second):
	}
	return c.Read()
}
