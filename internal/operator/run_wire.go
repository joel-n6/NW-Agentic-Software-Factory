package operator

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// RunCommand names a versioned decision, never an account, file or command.
// A zero value requests the current view without modifying the journal.
type RunCommand struct {
	Target   string `json:"target"`
	Sequence int    `json:"sequence"`
	Request  string `json:"request"`
	Action   string `json:"action"`
}

func (q RunCommand) Valid() bool {
	if q == (RunCommand{}) {
		return true
	}
	switch q.Action {
	case "pause", "resume", "stop", "deny":
		return q.Sequence >= 0 && contracts.IsDigest(q.Target) && contracts.IsDigest(q.Request)
	}
	return false
}

type RunView struct {
	Target   string                       `json:"target"`
	Sequence int                          `json:"sequence"`
	Pull     contracts.ReviewPullIdentity `json:"pull"`
	Expires  time.Time                    `json:"expires"`
	State    string                       `json:"state"`
	Pending  bool                         `json:"pending"`
}

func (v RunView) ValidFor(b NoticeBinding, q RunCommand) bool {
	if v.Pull.Scope != b.Scope || v.Pull.Validate() != nil || !contracts.IsDigest(v.Target) || v.Sequence < 0 || v.Expires.IsZero() || v.Expires.Location() != time.UTC {
		return false
	}
	switch v.State {
	case "running", "paused", "denied", "stopped", "merged":
	default:
		return false
	}
	if v.State == "merged" && v.Pending {
		return false
	}
	if q == (RunCommand{}) {
		return true
	}
	return q.Valid() && v.Target == q.Target && v.Sequence > q.Sequence && v.Sequence-1 == q.Sequence &&
		(q.Action == "resume" && v.State == "running" && !v.Pending || q.Action == "pause" && v.State == "paused" || q.Action == "stop" && v.State == "stopped" || q.Action == "deny" && v.State == "denied")
}

type runRequest struct {
	Binding string     `json:"binding"`
	Command RunCommand `json:"command"`
}
type runReply struct {
	Request string  `json:"request"`
	View    RunView `json:"view"`
}

func (e NoticeEndpoint) runSocket() string { return filepath.Join(e.base, "notice-run", "run.sock") }

// ControlRun authenticates both the provisioned installation and the live
// service. No automatic retries, including after a lost response.
func (e NoticeEndpoint) ControlRun(ctx context.Context, q RunCommand) (RunView, error) {
	var zero RunView
	if !q.Valid() || !e.current() || os.Getuid() != int(e.binding.OperatorUID) || os.Geteuid() != os.Getuid() {
		return zero, errNotice
	}
	info, err := os.Lstat(e.runSocket())
	if err != nil || info.Mode()&os.ModeSocket == 0 || !private(info, e.binding.ServiceUID, 0620) {
		return zero, errNotice
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", e.runSocket())
	if err != nil {
		return zero, errNotice
	}
	defer conn.Close()
	c, ok := conn.(*net.UnixConn)
	if !ok {
		return zero, errNotice
	}
	deadline, _ := ctx.Deadline()
	digest, err := e.binding.authenticate(c, false)
	if err != nil || c.SetDeadline(deadline) != nil || ctx.Err() != nil || !e.current() {
		return zero, errNotice
	}
	req := runRequest{digest, q}
	hash, err := contracts.Digest(req)
	var response runReply
	if err != nil || writeNoticeFrame(c, req) != nil || readNoticeFrame(c, &response) != nil || response.Request != hash || !response.View.ValidFor(e.binding, q) || !e.current() {
		return zero, errNotice
	}
	return response.View, nil
}

type RunHandler func(context.Context, uint32, RunCommand) (RunView, error)

func (b NoticeBinding) runFrame(ctx context.Context, c *net.UnixConn, digest string, handler RunHandler) error {
	var req runRequest
	if readNoticeFrame(c, &req) != nil || req.Binding != digest || !req.Command.Valid() || ctx.Err() != nil {
		return errNotice
	}
	hash, err := contracts.Digest(req)
	if err != nil {
		return errNotice
	}
	v, err := handler(ctx, b.OperatorUID, req.Command)
	if err != nil || !v.ValidFor(b, req.Command) {
		return errNotice
	}
	return writeNoticeFrame(c, runReply{hash, v})
}

func (e NoticeEndpoint) serveRun(ctx context.Context, c *net.UnixConn, handler RunHandler) {
	defer c.Close()
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	digest, err := e.binding.authenticate(c, true)
	if err != nil || c.SetDeadline(deadline) != nil {
		return
	}
	_ = e.binding.runFrame(ctx, c, digest, func(ctx context.Context, uid uint32, q RunCommand) (RunView, error) {
		if !e.current() || ctx.Err() != nil {
			return RunView{}, errNotice
		}
		return handler(ctx, uid, q)
	})
}

// StartRunControl binds synchronously. Stop joins the listener before the
// controller closes its journal. A lost listener cancels further publication.
func (e NoticeEndpoint) StartRunControl(parent context.Context, handler RunHandler, hold context.CancelFunc) (func() error, error) {
	if handler == nil || hold == nil || !e.current() || os.Getuid() != int(e.binding.ServiceUID) || os.Geteuid() != os.Getuid() {
		return nil, errNotice
	}
	ctx, cancel := context.WithCancel(parent)
	server, err := bindLocalSocket(ctx, e.runSocket(), true)
	if err != nil {
		cancel()
		return nil, errNotice
	}
	done := make(chan error, 1)
	go func() {
		stop := context.AfterFunc(ctx, func() { _ = server.listener.Close() })
		defer stop()
		var result error
		for ctx.Err() == nil {
			c, err := server.listener.AcceptUnix()
			if err != nil {
				if ctx.Err() == nil || !errors.Is(err, net.ErrClosed) {
					result = errNotice
				}
				break
			}
			e.serveRun(ctx, c, handler)
			if !e.current() {
				result = errNotice
				break
			}
		}
		if result != nil {
			hold()
		}
		done <- errors.Join(result, server.Close())
	}()
	return func() error { cancel(); return <-done }, nil
}
