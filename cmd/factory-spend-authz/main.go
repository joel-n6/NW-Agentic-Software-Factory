// Command factory-spend-authz is the local external-authorization pilot. It
// never connects to a provider or forwards requests itself.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/lima"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/spend"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: factory-spend-authz <init|serve|serve-pending|reserved-dispatch|public-task-projection> [options]")
	}
	action := args[0]
	fs := flag.NewFlagSet(action, flag.ContinueOnError)
	state := fs.String("state", "", "Existing operator-owned private pool directory")
	switch action {
	case "public-task-projection":
		input := fs.String("input", "", "Reviewed public task and exact preimage JSON")
		format := fs.String("format", "proof", "Output proof with a trailing newline, or exact generation or input-tokens JSON bytes without a newline")
		fs.SetOutput(io.Discard)
		if err := fs.Parse(args[1:]); err != nil || fs.NArg() != 0 || *input == "" || *state != "" {
			if errors.Is(err, flag.ErrHelp) {
				fs.SetOutput(os.Stderr)
				fs.Usage()
			}
			return errors.New("supply only the reviewed public task input")
		}
		if *format != "proof" && *format != "generation" && *format != "input-tokens" {
			return errors.New("public task projection format must be proof, generation, or input-tokens")
		}
		var task contracts.PublicTaskInput
		if err := jsoninput.Load(*input, &task); err != nil {
			return err
		}
		if *format == "proof" {
			projection, err := spend.ReviewPublicTask(task)
			if err != nil {
				return err
			}
			return json.NewEncoder(os.Stdout).Encode(projection)
		}
		_, generation, count, err := spend.ReviewPublicTaskBodies(task)
		if err != nil {
			return err
		}
		body := generation
		if *format == "input-tokens" {
			body = count
		}
		// These bytes are the body to hash or pass to curl --data-binary.
		_, err = os.Stdout.Write(body)
		return err
	case "init":
		ceiling := fs.Int64("limit-micro-usd", 0, "Reviewed hard ceiling in integer micro-USD")
		if err := fs.Parse(args[1:]); err != nil || fs.NArg() != 0 || *state == "" {
			return errors.New("supply the private state directory and limit")
		}
		pool, err := spend.Init(*state, *ceiling)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(pool)
	case "serve":
		config := fs.String("grant", "", "Private reviewed one-launch JSON grant")
		address := fs.String("listen", "127.0.0.1:0", "IPv4 loopback listen address")
		if err := fs.Parse(args[1:]); err != nil || fs.NArg() != 0 || *state == "" || *config == "" {
			return errors.New("supply the private state and grant")
		}
		grant, err := spend.LoadGrant(*config)
		if err != nil {
			return err
		}
		handler, err := spend.NewAuthorizer(ctx, *state, grant)
		if err != nil {
			return err
		}
		return serve(ctx, *address, handler, "", nil)
	case "reserved-dispatch":
		config := fs.String("enrollment", "", "Private reviewed launch terms and host route digest")
		if err := fs.Parse(args[1:]); err != nil || fs.NArg() != 0 || *state == "" || *config == "" {
			return errors.New("supply the private state and enrollment")
		}
		enrollment, err := spend.LoadPendingEnrollment(*config)
		if err != nil {
			return err
		}
		dispatch, err := spend.ReservedDispatch(ctx, *state, enrollment)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(struct {
			DispatchID string `json:"dispatch_id"`
		}{dispatch})
	case "serve-pending":
		config := fs.String("enrollment", "", "Private reviewed launch terms and host route digest")
		address := fs.String("listen", "127.0.0.1:0", "IPv4 loopback listen address")
		reviewDir := fs.String("review-dir", "", "Private owner directory for review.sock")
		reviewed := fs.Bool("reviewed-gateway", false, "Require the separately priced provider route and worker profile")
		preview := fs.Bool("preview-reviewed-gateway", false, "Expose one owner-only request preview and deny every permit")
		publicTask := fs.Bool("public-task-gateway", false, "Require the enrolled public-file task projection and worker profile")
		if err := fs.Parse(args[1:]); err != nil || fs.NArg() != 0 || *state == "" || *config == "" || *reviewDir == "" {
			return errors.New("supply the private state, enrollment, and review directory")
		}
		enrollment, err := spend.LoadPendingEnrollment(*config)
		if err != nil {
			return err
		}
		// Select the host gateway recipe independently of the operator's exact
		// worker hash. The in-guest responder uses a different native profile.
		paidClamp := enrollment.Quote != nil && !enrollment.PreviewOnly
		if *preview != enrollment.PreviewOnly || *reviewed != paidClamp ||
			*publicTask != (enrollment.PublicTask != nil) || (*publicTask && *reviewed) {
			return errors.New("gateway mode must match its reviewed enrollment")
		}
		profile := lima.NativeProfileFor(true)
		if *publicTask {
			profile = lima.PublicTaskNativeProfileFor(enrollment.PublicTask.Binding.Model)
		} else if *reviewed || *preview {
			profile = lima.ReviewedNativeProfileSHA256()
		}
		handler, err := spend.NewPendingAuthorizer(ctx, *state, enrollment, profile, spend.ReviewWindow)
		if err != nil {
			return err
		}
		return serve(ctx, *address, handler, *reviewDir, handler.ReviewHandler())
	default:
		return errors.New("unknown spend authorization command")
	}
}

func serve(ctx context.Context, address string, handler http.Handler, reviewDir string, reviewHandler http.Handler) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil || host != "127.0.0.1" {
		return errors.New("the authorizer listener must use 127.0.0.1")
	}
	listener, err := net.Listen("tcp4", address)
	if err != nil {
		return errors.New("cannot bind loopback authorizer")
	}
	defer listener.Close()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	server := newServer(ctx, handler)
	results := make(chan error, 2)
	var reviewPath string
	if reviewHandler != nil {
		review, path, err := listenReview(reviewDir)
		if err != nil {
			return err
		}
		defer review.Close()
		reviewPath = path
		reviewServer := newServer(ctx, reviewHandler)
		defer reviewServer.Close()
		go func() { results <- reviewServer.Serve(review) }()
	}
	if err := json.NewEncoder(os.Stdout).Encode(struct {
		Address string `json:"address"`
		Review  string `json:"review_socket,omitempty"`
	}{listener.Addr().String(), reviewPath}); err != nil {
		return err
	}

	go func() { results <- server.Serve(listener) }()
	defer server.Close()
	select {
	case <-ctx.Done():
		return nil
	case <-results:
		return errors.New("local authorizer listener stopped unexpectedly")
	}
}

func newServer(ctx context.Context, handler http.Handler) *http.Server {
	return &http.Server{Handler: handler, ReadHeaderTimeout: 500 * time.Millisecond, ReadTimeout: time.Second,
		WriteTimeout: 2 * time.Second, IdleTimeout: time.Second, MaxHeaderBytes: 8192,
		BaseContext: func(net.Listener) context.Context { return ctx }}
}

func listenReview(directory string) (*net.UnixListener, string, error) {
	info, err := os.Lstat(directory)
	if !filepath.IsAbs(directory) || err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
		return nil, "", errors.New("review requires an absolute private directory with mode 0700")
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != uint32(os.Geteuid()) {
		return nil, "", errors.New("review directory must be owned by the authorizer operator")
	}
	path := filepath.Join(directory, "review.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, "", errors.New("cannot bind private review socket")
	}
	if err := os.Chmod(path, 0o600); err != nil {
		listener.Close()
		return nil, "", errors.New("cannot secure private review socket")
	}
	return listener, path, nil
}
