package operator

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// Server holds the socket ownership lock until its listener has been closed
// and its exact socket file has been cleaned up.
type Server struct {
	listener *net.UnixListener
	http     *http.Server
	dir      *os.Root
	lock     *os.File
	file     os.FileInfo
	name     string
}

func Bind(ctx context.Context, path string, operation Handler) (*Server, error) {
	return BindWithViews(ctx, path, operation, ViewHandlers{})
}

// BindWithViews adds read-only views subject to the same peer identity checks.
func BindWithViews(ctx context.Context, path string, operation Handler, views ViewHandlers) (*Server, error) {
	if operation == nil {
		return nil, errors.New("operator handler required")
	}
	s, err := bindLocalSocket(ctx, path, false)
	if err != nil {
		return nil, err
	}
	owner := uint32(os.Geteuid())
	s.http = &http.Server{Handler: handle(owner, operation, views), ReadHeaderTimeout: 2 * time.Second,
		ReadTimeout: 4 * time.Second, WriteTimeout: 11 * time.Second, IdleTimeout: time.Second, MaxHeaderBytes: 4096,
		BaseContext: func(net.Listener) context.Context { return ctx }, ConnContext: socketPeer}
	s.http.SetKeepAlivesEnabled(false)
	return s, nil
}

// The separate exception endpoint shares inode and crash recovery with the
// owner socket. Only the exception listener can use the group-searchable parent.
func bindLocalSocket(ctx context.Context, path string, notice bool) (*Server, error) {
	dirMode, socketMode := os.FileMode(0700), os.FileMode(0600)
	if notice {
		dirMode, socketMode = 0710, 0620
	}
	if (runtime.GOOS != "darwin" && runtime.GOOS != "linux") ||
		!filepath.IsAbs(path) || filepath.Clean(path) != path || filepath.Dir(path) == path {
		return nil, errors.New("operator socket requires an absolute path on macOS or Linux")
	}
	parent := filepath.Dir(path)
	owner := uint32(os.Geteuid())
	info, err := os.Lstat(parent)
	if err != nil || !info.IsDir() || !private(info, owner, dirMode) {
		if notice {
			return nil, errNotice
		}
		return nil, errors.New("operator socket directory must be owner-only mode 0700")
	}
	canonical, err := filepath.EvalSymlinks(parent)
	if err != nil {
		return nil, errors.New("cannot resolve private operator socket directory")
	}
	path = filepath.Join(canonical, filepath.Base(path))
	if len(path) > 103 {
		return nil, errors.New("canonical operator socket path exceeds 103 bytes")
	}
	dir, err := os.OpenRoot(canonical)
	if err != nil {
		return nil, errors.New("cannot pin private operator socket directory")
	}
	s := &Server{dir: dir, name: filepath.Base(path)}
	ok := false
	defer func() {
		if !ok {
			_ = s.Close()
		}
	}()
	opened, err := dir.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		return nil, errors.New("operator directory identity changed")
	}
	s.lock, err = dir.OpenFile(s.name+".lock", os.O_RDWR|os.O_CREATE|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0o600)
	if err != nil {
		return nil, errors.New("cannot open private operator socket lock")
	}
	locked, err := s.lock.Stat()
	if err != nil || !locked.Mode().IsRegular() || !private(locked, owner, 0o600) {
		return nil, errors.New("operator socket lock must be a private regular file")
	}
	if err := unix.Flock(int(s.lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return nil, errors.New("operator socket is already owned by another launcher")
	}
	if err := retireStale(ctx, dir, s.name, path, owner); err != nil {
		return nil, err
	}
	s.listener, err = net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, errors.New("cannot bind operator socket")
	}
	s.listener.SetUnlinkOnClose(false)
	created, err := dir.Lstat(s.name)
	if err != nil || created.Mode()&os.ModeSocket == 0 || !owns(created, owner) {
		return nil, errors.New("cannot verify operator socket inode")
	}
	s.file = created
	if notice && created.Sys().(*syscall.Stat_t).Gid != opened.Sys().(*syscall.Stat_t).Gid {
		return nil, errNotice
	}
	if err := dir.Chmod(s.name, socketMode); err != nil {
		return nil, errors.New("cannot set local socket permissions")
	}
	body, err := dir.Lstat(s.name)
	if err != nil || !os.SameFile(s.file, body) || !private(body, owner, socketMode) {
		return nil, errors.New("operator socket identity or permissions changed")
	}
	ok = true
	return s, nil
}

func private(info os.FileInfo, owner uint32, mode os.FileMode) bool {
	return owns(info, owner) && info.Mode().Perm() == mode
}

func owns(info os.FileInfo, owner uint32) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == owner
}

func retireStale(ctx context.Context, dir *os.Root, name, path string, owner uint32) error {
	old, err := dir.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	// The parent is already private. Accept an own socket left by a crash
	// between listen and chmod, after confirming there is no listener.
	if err != nil || old.Mode()&os.ModeSocket == 0 || !owns(old, owner) {
		return errors.New("existing operator socket path is not a socket owned by this user")
	}
	conn, err := (&net.Dialer{Timeout: 250 * time.Millisecond}).DialContext(ctx, "unix", path)
	if err == nil {
		_ = conn.Close()
		return errors.New("an operator socket is already listening")
	}
	if !errors.Is(err, syscall.ECONNREFUSED) {
		return errors.New("existing operator socket state is unconfirmed")
	}
	now, err := dir.Lstat(name)
	if err != nil || !os.SameFile(old, now) || dir.Remove(name) != nil {
		return errors.New("cannot retire the verified stale operator socket")
	}
	return nil
}

func socketPeer(ctx context.Context, conn net.Conn) context.Context {
	return context.WithValue(ctx, peerKey{}, identify(conn))
}

func identify(conn net.Conn) peer {
	uid, err := ReadPeerUID(conn)
	return peer{uid: uid, valid: err == nil}
}

// ReadPeerUID identifies an accepted Unix stream peer using kernel credentials.
func ReadPeerUID(conn net.Conn) (uint32, error) {
	u, ok := conn.(*net.UnixConn)
	if !ok {
		return 0, errors.New("expected Unix stream peer credentials")
	}
	raw, err := u.SyscallConn()
	if err != nil {
		return 0, err
	}
	var uid uint32
	var identityErr error
	if err := raw.Control(func(fd uintptr) {
		uid, identityErr = peerUID(int(fd))
	}); err != nil {
		return 0, err
	}
	return uid, identityErr
}

func (s *Server) Serve() error {
	if err := s.http.Serve(s.listener); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// Shutdown stops accepting requests and waits for active handlers. Close
// retires the socket inode and ownership lock after the handlers have drained.
func (s *Server) Shutdown(ctx context.Context) error {
	return s.http.Shutdown(ctx)
}

// Close keeps the ownership lock until cleanup of the exact bound inode.
func (s *Server) Close() error {
	var err error
	if s.http != nil {
		err = errors.Join(err, s.http.Close())
	}
	if s.listener != nil {
		if closeErr := s.listener.Close(); !errors.Is(closeErr, net.ErrClosed) {
			err = errors.Join(err, closeErr)
		}
	}
	if s.file != nil {
		current, statErr := s.dir.Lstat(s.name)
		switch {
		case errors.Is(statErr, os.ErrNotExist):
		case statErr != nil:
			err = errors.Join(err, statErr)
		case !os.SameFile(s.file, current):
			err = errors.Join(err, errors.New("operator socket inode changed before cleanup"))
		default:
			err = errors.Join(err, s.dir.Remove(s.name))
		}
	}
	if s.lock != nil {
		err = errors.Join(err, s.lock.Close())
	}
	return errors.Join(err, s.dir.Close())
}
