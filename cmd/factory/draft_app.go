package main

import (
	"context"
	"flag"
	"io"
	"os"

	"golang.org/x/sys/unix"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/control"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
)

func draftAppCommand(ctx context.Context, args []string, help io.Writer, jwt io.Reader) (any, error) {
	flags := flag.NewFlagSet("draft-app-check", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	enrollmentPath := flags.String("enrollment", "", "Independent local repository enrollment JSON")
	targetPath := flags.String("target", "", "Reviewed public GitHub target JSON")
	installationPath := flags.String("installation", "", "Reviewed publisher App, installation and account IDs JSON")
	effect := flags.String("effect", "", "Permission to test: push (Contents write) or draft (Pull requests write)")
	stdin := flags.Bool("app-jwt-stdin", false, "Read a signed App JWT from standard input, issue one scoped token, inspect it and revoke it")
	err := flags.Parse(args)
	if err == flag.ErrHelp {
		flags.SetOutput(help)
		flags.PrintDefaults()
		return nil, err
	}
	if err != nil || flags.NArg() != 0 || *enrollmentPath == "" || *targetPath == "" || *installationPath == "" ||
		(*effect != "push" && *effect != "draft") || !*stdin {
		// An unrecognized argument may contain a credential.
		return nil, contracts.Reject(contracts.CodeInvalid, "supply --enrollment, --target, --installation, --effect push|draft and --app-jwt-stdin")
	}

	jwt, err = draftJWTInput(ctx, jwt)
	if err != nil {
		return nil, err
	}
	e, err := control.LoadEnrollment(*enrollmentPath)
	if err != nil {
		return nil, err
	}
	var target github.Target
	if err := jsoninput.Load(*targetPath, &target); err != nil {
		return nil, err
	}
	var installation github.AppInstallationTarget
	if err := jsoninput.Load(*installationPath, &installation); err != nil {
		return nil, err
	}
	return github.VerifyAppScope(ctx, e, target, installation, *effect, jwt)
}

func draftJWTInput(ctx context.Context, jwt io.Reader) (io.Reader, error) {
	if file, ok := jwt.(*os.File); ok {
		info, err := file.Stat()
		if err != nil || info.Mode()&os.ModeCharDevice != 0 {
			return nil, contracts.Reject(contracts.CodeInvalid, "pipe or redirect the signed App JWT to standard input")
		}
		return signerInput{ctx: ctx, file: file}, nil
	}
	return jwt, nil
}

// An external signer can stall before writing or before closing the pipe.
// Poll the inherited descriptor so the CLI deadline and interrupt still work.
type signerInput struct {
	ctx  context.Context
	file *os.File
}

func (s signerInput) Read(dst []byte) (int, error) {
	fds := []unix.PollFd{{Fd: int32(s.file.Fd()), Events: unix.POLLIN}}
	for s.ctx.Err() == nil {
		n, err := unix.Poll(fds, 100)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return 0, err
		}
		if n > 0 {
			return s.file.Read(dst)
		}
	}
	return 0, s.ctx.Err()
}
