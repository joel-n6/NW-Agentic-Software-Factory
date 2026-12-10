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
