package dashboard

import (
	"context"
	"sync"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/subscription"
)

// Subscription prompts outlive the POST that starts them, but stay within the
// console lifetime. Wait for the CLI to exit before allowing factory gui to return.
type subscriptionPrompts struct {
	context context.Context
	cancel  context.CancelFunc
	mu      sync.Mutex
	active  sync.WaitGroup
}

func newSubscriptionPrompts(parent context.Context) *subscriptionPrompts {
	ctx, cancel := context.WithCancel(parent)
	return &subscriptionPrompts{context: ctx, cancel: cancel}
}

// start takes ownership of the reservation, releasing it if the console has
// already closed. Nothing launches once request has ended; the sign-in then
// runs within the console lifetime.
func (p *subscriptionPrompts) start(request context.Context, reservation *subscription.Reservation, before string) (<-chan string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.context.Err(); err != nil {
		reservation.Release()
		return nil, err
	}
	results, err := subscription.StartLogin(p.context, request, reservation, before)
	if err != nil {
		return nil, err
	}
	p.active.Add(1)
	result := make(chan string, 1)
	go func() {
		defer p.active.Done()
		defer close(result)
		if state, ok := <-results; ok {
			result <- state
		}
	}()
	return result, nil
}

// status runs a status readback inside the console lifetime. Shutdown waits
// for it, and it ends when either the request or the console ends.
func (p *subscriptionPrompts) status(request context.Context, id string) string {
	p.mu.Lock()
	if p.context.Err() != nil {
		p.mu.Unlock()
		return subscription.Unconfirmed
	}
	p.active.Add(1)
	p.mu.Unlock()
	defer p.active.Done()
	ctx, cancel := context.WithCancel(p.context)
	defer cancel()
	stop := context.AfterFunc(request, cancel)
	defer stop()
	return subscription.Status(ctx, id)
}

func (p *subscriptionPrompts) close() {
	p.mu.Lock()
	p.cancel()
	p.mu.Unlock()
	p.active.Wait()
}

// subscriptionProbe shares one status readback among concurrent requests, so
// reloads and extra tabs cannot multiply harness processes.
type subscriptionProbe struct {
	// prompts supplies the console lifetime and awaits the probe at shutdown.
	prompts *subscriptionPrompts
	read    func(context.Context) []subscription.Account
	mu      sync.Mutex
	running chan struct{}
	latest  []subscription.Account
}

// accounts returns the shared readback, or nil when the request ends first.
func (p *subscriptionProbe) accounts(request context.Context) []subscription.Account {
	p.mu.Lock()
	if p.running == nil {
		p.prompts.mu.Lock()
		if p.prompts.context.Err() != nil {
			p.prompts.mu.Unlock()
			p.mu.Unlock()
			return nil
		}
		p.prompts.active.Add(1)
		p.prompts.mu.Unlock()
		done := make(chan struct{})
		p.running = done
		go func() {
			defer p.prompts.active.Done()
			// The probe belongs to the console, not to the first requester.
			latest := p.read(p.prompts.context)
			p.mu.Lock()
			p.latest, p.running = latest, nil
			p.mu.Unlock()
			close(done)
		}()
	}
	done := p.running
	p.mu.Unlock()
	select {
	case <-done:
		p.mu.Lock()
		defer p.mu.Unlock()
		return p.latest
	case <-request.Done():
		return nil
	}
}
