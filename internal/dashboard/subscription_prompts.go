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

func (p *subscriptionPrompts) start(id string) (<-chan string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.context.Err(); err != nil {
		return nil, err
	}
	results, err := subscription.StartLogin(p.context, id)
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

func (p *subscriptionPrompts) close() {
	p.mu.Lock()
	p.cancel()
	p.mu.Unlock()
	p.active.Wait()
}

// subscriptionProbe shares one status readback among concurrent requests, so
// reloads and extra tabs cannot multiply harness processes.
type subscriptionProbe struct {
	context context.Context
	read    func(context.Context) []subscription.Account
	mu      sync.Mutex
	running chan struct{}
	latest  []subscription.Account
}

// accounts returns the shared readback, or nil when the request ends first.
func (p *subscriptionProbe) accounts(request context.Context) []subscription.Account {
	p.mu.Lock()
	if p.running == nil {
		done := make(chan struct{})
		p.running = done
		go func() {
			// The probe belongs to the console, not to the first requester.
			latest := p.read(p.context)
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
