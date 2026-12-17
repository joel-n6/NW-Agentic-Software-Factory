// The trial reader owns only the evidence App key and a fixed read protocol.
package main

import (
	"context"
	"os"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/appsign"
)

func main() {
	if len(os.Args) != 1 || os.Geteuid() == 0 || os.Getuid() != os.Geteuid() {
		os.Exit(1)
	}
	b, err := github.InstalledReader()
	if err != nil {
		os.Exit(1)
	}
	pin := appsign.Pin{AppID: b.Reader.App.AppID, PublicSHA256: b.Reader.PublicSHA256}
	jwt, err := pin.Reader(b.Reader.App.AppID)
	if err != nil {
		os.Exit(1)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Minute)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { os.Stdin.Close() })
	defer stop()
	if github.ServeReader(ctx, b, jwt, os.Stdin, os.Stdout) != nil {
		os.Exit(1)
	}
}
