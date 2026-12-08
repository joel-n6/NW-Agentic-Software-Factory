package main

import (
	"context"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/operator"
	"golang.org/x/time/rate"
)

const (
	maxBrokerConnections = 16
	maxPeerConnections   = 4
	// One status probe may outlive its client while Keychain is stalled.
	// The control socket keeps the four cancellation slots separate.
	maxControlConnections = maxPeerConnections + 1
	maxTrackedPeers       = 64
	acceptsPerSecond      = 32
	acceptBurst           = 16
	// Let a peer's request bucket refill before idle eviction can reset it.
	peerIdle = 15 * time.Second
)

type peerQuota struct {
	connections int
	requests    *rate.Limiter
	closures    *rate.Limiter
	lastUsed    time.Time
}

type peerQuotas struct {
	mu            sync.Mutex
	connections   int
	global        *rate.Limiter
	closureGlobal *rate.Limiter
	control       bool
	peers         map[uint32]*peerQuota
}

func newPeerQuotas() *peerQuotas {
	return &peerQuotas{global: rate.NewLimiter(8, 16), closureGlobal: rate.NewLimiter(8, 16), peers: make(map[uint32]*peerQuota)}
}

func (q *peerQuotas) admit(uid uint32, now time.Time) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.connections >= maxBrokerConnections {
		return false
	}
	p := q.peers[uid]
	if p == nil {
		if len(q.peers) >= maxTrackedPeers {
			for identity, entry := range q.peers {
				if entry.connections == 0 && now.Sub(entry.lastUsed) >= peerIdle {
					delete(q.peers, identity)
				}
			}
		}
		if len(q.peers) >= maxTrackedPeers {
			return false
		}
		p = &peerQuota{requests: rate.NewLimiter(2, 4), closures: rate.NewLimiter(2, 4)}
		q.peers[uid] = p
	}
	perPeerLimit := maxPeerConnections
	if q.control {
		perPeerLimit = maxControlConnections
	}
	if p.connections >= perPeerLimit {
		return false
	}
	p.connections++
	q.connections++
	p.lastUsed = now
	return true
}

func (q *peerQuotas) release(uid uint32) {
	q.mu.Lock()
	defer q.mu.Unlock()
	p := q.peers[uid]
	p.connections--
	q.connections--
	p.lastUsed = time.Now()
}

func (q *peerQuotas) allow(uid uint32, now time.Time) bool {
	return q.allowClass(uid, now, false)
}

func (q *peerQuotas) allowClass(uid uint32, now time.Time, closure bool) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	p := q.peers[uid]
	if p == nil || p.connections == 0 {
		return false
	}
	p.lastUsed = now
	// A client that exceeds its own rate does not use a shared token.
	if closure {
		return p.closures.AllowN(now, 1) && q.closureGlobal.AllowN(now, 1)
	}
	return p.requests.AllowN(now, 1) && q.global.AllowN(now, 1)
}

type quotaListener struct {
	controllerUID *uint32
	*net.UnixListener
	quotas      *peerQuotas
	ctx         context.Context
	cancel      context.CancelFunc
	waitAttempt func(context.Context) error
}

func newQuotaListener(listener *net.UnixListener, quotas *peerQuotas) *quotaListener {
	ctx, cancel := context.WithCancel(context.Background())
	return &quotaListener{UnixListener: listener, quotas: quotas, ctx: ctx, cancel: cancel,
		waitAttempt: rate.NewLimiter(acceptsPerSecond, acceptBurst).Wait}
}

func (l *quotaListener) Close() error {
	// Shutdown can find Accept blocked on either the budget or the socket.
	l.cancel()
	return l.UnixListener.Close()
}

func (l *quotaListener) Accept() (net.Conn, error) {
	for {
		// Accept, peer lookup, and rejected connections all cost work. Meter
		// these attempts independently from admitted peers' HTTP quotas.
		if err := l.waitAttempt(l.ctx); err != nil {
			return nil, net.ErrClosed
		}
		conn, err := l.AcceptUnix()
		if err != nil {
			return nil, err
		}
		uid, err := operator.ReadPeerUID(conn)
		if err == nil && (l.controllerUID == nil || uid == *l.controllerUID) && l.quotas.admit(uid, time.Now()) {
			return &quotaConn{Conn: conn, uid: uid, quotas: l.quotas}, nil
		}
		_ = conn.Close()
	}
}

type quotaConn struct {
	net.Conn
	uid    uint32
	quotas *peerQuotas
	once   sync.Once
}

func (c *quotaConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(func() { c.quotas.release(c.uid) })
	return err
}

type brokerPeerKey struct{}

func brokerConnContext(ctx context.Context, conn net.Conn) context.Context {
	if c, ok := conn.(*quotaConn); ok {
		return context.WithValue(ctx, brokerPeerKey{}, c.uid)
	}
	return ctx
}

func brokerPeerUID(ctx context.Context) (uint32, bool) {
	uid, ok := ctx.Value(brokerPeerKey{}).(uint32)
	return uid, ok
}

// Account quotas apply before request decoding or opening the spend state.
func (q *peerQuotas) limitRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		uid, ok := brokerPeerUID(r.Context())
		if !ok {
			http.Error(w, "missing broker peer identity", http.StatusForbidden)
			return
		}
		closure := q.control && r.Method == http.MethodPost &&
			(r.RequestURI == revokePath || r.RequestURI == closeUnstartedPath)
		if !q.allowClass(uid, time.Now(), closure) {
			http.Error(w, "broker busy", http.StatusTooManyRequests)
			return
		}
		next.ServeHTTP(w, r)
	})
}
