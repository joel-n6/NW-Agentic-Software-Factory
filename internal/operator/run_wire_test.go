//go:build linux || darwin

package operator

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestRunFrame(t *testing.T) {
	b := noticeFixture()
	d, _ := b.digest()
	for _, mode := range []string{"pause", "read", "wrong-installation", "retarget", "unknown", "bad-version", "private", "wrong-repository", "expired-request"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			c, s := noticePair(t)
			query := RunCommand{Target: contracts.SHA256([]byte("target")), Request: contracts.SHA256([]byte("request")), Sequence: 3, Action: "pause"}
			req := runRequest{d, query}
			view := RunView{Target: query.Target, Sequence: 4, State: "paused", Expires: time.Now().UTC().Add(time.Hour), Pull: contracts.ReviewPullIdentity{Scope: b.Scope, PullID: 2, PullNumber: 1, Base: d, Head: query.Target}}
			switch mode {
			case "read":
				req.Command = RunCommand{}
			case "wrong-installation":
				req.Binding = query.Target
			case "retarget":
				view.Target = d
			case "unknown":
				req.Command.Action = "merge"
			case "bad-version":
				req.Command.Sequence = -1
			case "wrong-repository":
				view.Pull.Scope.RepositoryID = "another"
			case "expired-request":
				cancel()
			}
			var frame any = req
			if mode == "private" {
				frame = struct {
					runRequest
					Path string `json:"path"`
				}{req, "private"}
			}
			if err := writeNoticeFrame(c, frame); err != nil {
				t.Fatal(err)
			}
			called := false
			err := b.runFrame(ctx, s, d, func(_ context.Context, uid uint32, q RunCommand) (RunView, error) {
				called = true
				if uid != b.OperatorUID || q != req.Command {
					t.Fatal(uid, q)
				}
				return view, nil
			})
			switch mode {
			case "read", "pause":
				var got runReply
				hash, _ := contracts.Digest(req)
				if err != nil || !called || readNoticeFrame(c, &got) != nil || got.View != view || got.Request != hash {
					t.Fatal(err, got)
				}
			case "retarget", "wrong-repository":
				if err == nil || !called {
					t.Fatal(err, called)
				}
			default:
				if err == nil || called {
					t.Fatal(err, called)
				}
			}
		})
	}
}

func TestSameAccountCannotControlRun(t *testing.T) {
	c, s := noticePair(t)
	b := noticeFixture()
	b.ServiceUID = uint32(os.Getuid())
	b.OperatorUID = b.ServiceUID + 1
	if err := writeNoticeFrame(c, runRequest{}); err != nil {
		t.Fatal(err)
	}
	ep := NoticeEndpoint{binding: b}
	ep.serveRun(t.Context(), s, func(context.Context, uint32, RunCommand) (RunView, error) {
		t.Fatal("unverified peer")
		return RunView{}, nil
	})
	if _, err := b.authenticate(c, false); err == nil {
		t.Fatal("wrong controller")
	}
}
