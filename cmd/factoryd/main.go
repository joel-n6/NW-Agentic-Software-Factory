// factoryd polls Temporal for the credential-free development fixture.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/lima"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/control"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
)

func main() {
	flags := flag.NewFlagSet("factoryd", flag.ContinueOnError)
	path := flags.String("enrollment", "", "trusted fixture enrollment JSON")
	workerConfig := flags.String("worker-config", "", "operator configuration for the enrolled deterministic worker")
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
	if err := run(*path, *workerConfig); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(path, workerConfig string) error {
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
	if workerConfig == "" {
		return c.Serve(ctx)
	}
	var cfg lima.WorkerConfig
	if err := jsoninput.Load(workerConfig, &cfg); err != nil {
		return err
	}
	return c.ServeWithWorker(ctx, cfg)
}
