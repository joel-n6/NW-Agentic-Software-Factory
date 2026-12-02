// factoryd polls Temporal for the credential-free development fixture.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/lima"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/control"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/operator"
)

func main() {
	flags := flag.NewFlagSet("factoryd", flag.ContinueOnError)
	path := flags.String("enrollment", "", "trusted fixture enrollment JSON")
	workerConfig := flags.String("worker-config", "", "operator configuration for the enrolled deterministic worker")
	operatorSocket := flags.String("operator-socket", "", "absolute owner-only socket path for an enrolled operator")
	operatorReceipt := flags.String("operator-receipt", "", "existing verified receipt for the socket's enrollment")
	if err := flags.Parse(os.Args[1:]); err != nil {
		if err == flag.ErrHelp {
			return
		}
		os.Exit(2)
	}
	if *path == "" || flags.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "factoryd requires --enrollment PATH and no positional arguments")
		os.Exit(2)
	}
	if (*operatorSocket == "") != (*operatorReceipt == "") {
		fmt.Fprintln(os.Stderr, "factoryd requires --operator-socket and --operator-receipt together")
		os.Exit(2)
	}
	if err := run(*path, *workerConfig, *operatorSocket, *operatorReceipt); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(path, workerConfig, socket, receiptPath string) error {
	e, err := control.LoadEnrollment(path)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	startup, cancel := context.WithTimeout(ctx, 15*time.Second)
	c, err := control.Open(startup, e)
	cancel()
	if err != nil {
		return err
	}
	defer c.Close()
	serve := c.Serve
	if workerConfig != "" {
		var cfg lima.WorkerConfig
		if err := jsoninput.Load(workerConfig, &cfg); err != nil {
			return err
		}
		serve = func(ctx context.Context) error { return c.ServeWithWorker(ctx, cfg) }
	}
	if socket == "" {
		return serve(ctx)
	}
	receipt, err := control.LoadReceipt(receiptPath)
	if err != nil {
		return err
	}
	verify, done := context.WithTimeout(ctx, 10*time.Second)
	err = c.VerifyOperatorReceipt(verify, receipt)
	done()
	if err != nil {
		return err
	}
	server, err := operator.Bind(ctx, socket, func(call context.Context, _ uint32, request operator.Request) (contracts.Admission, error) {
		if request.Operation == operator.Status {
			return c.OperatorStatus(call, receipt, request.Manifest, request.RunID)
		}
		return c.SignalOperatorProcess(call, receipt, request.Manifest, request.RunID, request.Operation == operator.Cancel)
	})
	if err != nil {
		return err
	}
	finished := make(chan error, 1)
	go func() {
		err := server.Serve()
		if err != nil {
			stop()
		}
		finished <- err
	}()
	pollerErr := serve(ctx)
	stop()
	closeErr := server.Close()
	return errors.Join(pollerErr, closeErr, <-finished)
}
