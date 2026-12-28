package operator

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"golang.org/x/sys/unix"
)

// NoticeEndpoint is a snapshot of a single installer-provisioned binding.
// The shared directory is separate from the service's private journal.
type NoticeEndpoint struct {
	binding NoticeBinding
	base    string
}

func (e NoticeEndpoint) Binding() NoticeBinding { return e.binding }

func (e NoticeEndpoint) socket() string { return filepath.Join(e.base, "notice-run", "notice.sock") }

func OpenNoticeEndpoint() (NoticeEndpoint, error) {
	return openNoticeEndpoint("/Library/Application Support/NW Agentic Software Factory")
}

func openNoticeEndpoint(base string) (NoticeEndpoint, error) {
	var zero NoticeEndpoint
	if !filepath.IsAbs(base) || filepath.Clean(base) != base {
		return zero, errNotice
	}
	for dir := base; ; dir = filepath.Dir(dir) {
		info, err := os.Lstat(dir)
		if err != nil || !info.IsDir() || !owns(info, 0) || info.Mode().Perm()&022 != 0 {
			return zero, errNotice
		}
		if dir == "/" {
			break
		}
	}
	f, err := os.OpenFile(filepath.Join(base, "notice.json"), os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return zero, errNotice
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || !private(info, 0, 0640) || info.Size() <= 0 || info.Size() > 4096 {
		return zero, errNotice
	}
	raw, err := io.ReadAll(io.LimitReader(f, 4097))
	var b NoticeBinding
	if err != nil || int64(len(raw)) != info.Size() || jsoninput.Decode(raw, &b) != nil {
		return zero, errNotice
	}
	if _, err := b.digest(); err != nil {
		return zero, errNotice
	}
	run, err := os.Lstat(filepath.Join(base, "notice-run"))
	if err != nil || !run.IsDir() || !private(run, b.ServiceUID, 0710) || run.Sys().(*syscall.Stat_t).Gid != info.Sys().(*syscall.Stat_t).Gid {
		return zero, errNotice
	}
	return NoticeEndpoint{binding: b, base: base}, nil
}

func (e NoticeEndpoint) current() bool {
	pin, err := openNoticeEndpoint(e.base)
	return err == nil && pin == e
}

func (e NoticeEndpoint) Lookup(ctx context.Context, id string) (NoticeView, error) {
	return e.request(ctx, id, false)
}

func (e NoticeEndpoint) Claim(ctx context.Context, id string) (bool, error) {
	view, err := e.request(ctx, id, true)
	return view.Announce, err
}

func (e NoticeEndpoint) request(ctx context.Context, id string, claim bool) (NoticeView, error) {
	if !e.current() || os.Geteuid() != int(e.binding.OperatorUID) {
		return NoticeView{}, errNotice
	}
	info, err := os.Lstat(e.socket())
	if err != nil || info.Mode()&os.ModeSocket == 0 || !private(info, e.binding.ServiceUID, 0620) {
		return NoticeView{}, errNotice
	}
	return e.binding.Notice(ctx, e.socket(), id, claim)
}

// Listen serializes the small bounded requests. A failed request is local
// to its connection. Revocation prevents subsequent lookups, including one
// whose input was still arriving during a change of installation identity.
func (e NoticeEndpoint) Listen(ctx context.Context, lookup func(context.Context, string, bool) (NoticeView, error)) (result error) {
	if lookup == nil || !e.current() || os.Getuid() != int(e.binding.ServiceUID) || os.Geteuid() != os.Getuid() {
		return errNotice
	}
	server, err := bindLocalSocket(ctx, e.socket(), true)
	if err != nil {
		return errNotice
	}
	defer func() { result = errors.Join(result, server.Close()) }()
	stop := context.AfterFunc(ctx, func() { _ = server.listener.Close() })
	defer stop()
	for ctx.Err() == nil {
		conn, err := server.listener.AcceptUnix()
		if err != nil {
			if ctx.Err() != nil && errors.Is(err, net.ErrClosed) {
				return nil
			}
			return errNotice
		}
		e.handle(ctx, conn, lookup)
		if !e.current() {
			return errNotice
		}
	}
	return nil
}

func (e NoticeEndpoint) handle(ctx context.Context, c *net.UnixConn, lookup func(context.Context, string, bool) (NoticeView, error)) {
	request, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	_ = e.binding.ServeNotice(c, func(id string, claim bool) (NoticeView, error) {
		if request.Err() != nil || !e.current() {
			return NoticeView{}, errNotice
		}
		return lookup(request, id, claim)
	})
}
