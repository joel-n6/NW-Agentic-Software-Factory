// Command factory-spend-authz is the local external-authorization pilot. It
// never connects to a provider or forwards requests itself.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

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
		return errors.New("usage: factory-spend-authz <init|serve> --state DIRECTORY [options]")
	}
	action := args[0]
	fs := flag.NewFlagSet(action, flag.ContinueOnError)
	state := fs.String("state", "", "Existing operator-owned private pool directory")
	switch action {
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
		return serve(ctx, *state, *config, *address)
	default:
		return errors.New("unknown spend authorization command")
	}
}

func serve(ctx context.Context, state, config, address string) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil || host != "127.0.0.1" {
		return errors.New("the authorizer listener must use 127.0.0.1")
	}
	grant, err := spend.LoadGrant(config)
	if err != nil {
		return err
	}
	handler, err := spend.NewAuthorizer(ctx, state, grant)
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp4", address)
	if err != nil {
		return errors.New("cannot bind loopback authorizer")
	}
	defer listener.Close()
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 500 * time.Millisecond, ReadTimeout: time.Second,
		WriteTimeout: 2 * time.Second, IdleTimeout: time.Second, MaxHeaderBytes: 8192}
	if err := json.NewEncoder(os.Stdout).Encode(struct {
		Address string `json:"address"`
	}{listener.Addr().String()}); err != nil {
		return err
	}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdown); err != nil {
			_ = server.Close()
		}
	}()
	if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
		return errors.New("loopback authorizer stopped unexpectedly")
	}
	return nil
}
