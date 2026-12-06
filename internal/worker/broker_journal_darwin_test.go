package worker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/brokervault"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

type aclProbe struct {
	Binding DispatchBinding
	Request contracts.LaunchRequest
	Owner   uint32
	Permit  bool
}

// The runner account owns the journal. A separate unprivileged account uses
// only inherited read access, including after Stop atomically replaces the receipt.
func TestCrossAccountBrokerJournal(t *testing.T) {
	if input := os.Getenv("FACTORY_TEST_JOURNAL_PROBE"); input != "" {
		var p aclProbe
		if err := json.Unmarshal([]byte(input), &p); err != nil || os.Getuid() == 0 || uint32(os.Getuid()) == p.Owner {
			t.Fatal("expected a separate unprivileged broker identity", err)
		}
		attempted := false
		err := p.Binding.WithBrokerDispatch(t.Context(), p.Owner, p.Request.Ref, p.Request.ProfileSHA256, p.Request.Deadline, nil, brokervault.CheckWorkerJournalACL, func() error {
			attempted = true
			return nil
		})
		if (err == nil) != p.Permit || attempted != p.Permit {
			t.Fatalf("permit=%t admit=%t: %v", p.Permit, attempted, err)
		}
		if f, err := os.CreateTemp(p.Binding.StateRoot, "unexpected-write-"); err == nil {
			f.Close()
			t.Fatal("broker could modify the journal")
		} else if !errors.Is(err, fs.ErrPermission) {
			t.Fatal(err)
		}
		return
	}
	if os.Getenv("FACTORY_TEST_MACOS_JOURNAL_ACL") != "1" {
		t.Skip("requires a disposable macOS host with sudo -n -u _www")
	}
	dir, err := os.MkdirTemp("/private/tmp", "factory-journal-acl-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0711); err != nil {
		t.Fatal(err)
	}
	journal := filepath.Join(dir, "journal")
	if err := os.Mkdir(journal, 0700); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "journal.test")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	dst, err := os.OpenFile(bin, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0755)
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.Copy(dst, src)
	if err := errors.Join(err, dst.Close(), os.Chmod(bin, 0755)); err != nil {
		t.Fatal(err)
	}
	// Install on the empty root so future steps, receipt replacements and locks inherit it.
	for _, acl := range []string{"user:_www allow list,search,readattr,readsecurity,directory_inherit", "user:_www allow read,readattr,readsecurity,file_inherit,directory_inherit,only_inherit"} {
		if output, err := exec.CommandContext(t.Context(), "/bin/chmod", "+a", acl, journal).CombinedOutput(); err != nil {
			t.Fatalf("install read ACL: %v: %s", err, output)
		}
	}
	request, allow := managedRequest(t)
	request.Kind = contracts.KindReviewedCodex
	request.CredentialBroker = true
	request.FixtureSeconds = 0
	in, err := request.Invocation()
	if err != nil {
		t.Fatal(err)
	}
	allow.RequestSHA256 = in.RequestDigest
	runner := testRunner{start: func(_ context.Context, in contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
		o := observed(in, contracts.LaunchRunning)
		o.HeartbeatAt = &o.ObservedAt
		o.Native = &contracts.NativeObservation{ProfileSHA256: request.ProfileSHA256, CompanionUnit: in.CompanionUnit(), CompanionInvocationID: "gate-1", Prepared: request.Prepared, FilesVerified: true}
		return o, nil
	}, stop: func(context.Context, contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
		return contracts.RunnerObservation{}, errors.New("synthetic unconfirmed stop")
	}}
	svc := Service{Root: journal, Runner: runner, Authorize: authorizeWith(&allow)}
	if started := mustStart(t, svc, request); started.State != contracts.LaunchRunning {
		t.Fatal("expected affirmative running evidence", started.State)
	}
	id, err := JournalID(journal)
	if err != nil {
		t.Fatal(err)
	}
	p := aclProbe{Binding: DispatchBinding{StateRoot: journal, JournalSHA256: id, RequestSHA256: in.RequestDigest}, Request: request, Owner: uint32(os.Getuid()), Permit: true}
	probe := func() {
		t.Helper()
		data, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(t.Context(), "/usr/bin/sudo", "-n", "-u", "_www", "/usr/bin/env", "-i", "FACTORY_TEST_JOURNAL_PROBE="+string(data), bin, "-test.run=^TestCrossAccountBrokerJournal$")
		cmd.Dir = dir
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("cross-account dispatch fence: %v: %s", err, output)
		}
	}
	probe()
	key, err := stepKey(request.Ref)
	if err != nil {
		t.Fatal(err)
	}
	step := filepath.Join(journal, key)
	for _, fixture := range []struct{ path, ace string }{
		{journal, "user:nobody allow add_file,directory_inherit,only_inherit"},
		{step, "user:nobody allow delete_child"},
		{filepath.Join(step, "lock"), "user:nobody allow writesecurity"},
		{filepath.Join(step, intentFile), "user:nobody allow write"},
		{filepath.Join(step, receiptFile), "user:nobody allow write"},
	} {
		if output, err := exec.CommandContext(t.Context(), "/bin/chmod", "+a", fixture.ace, fixture.path).CombinedOutput(); err != nil {
			t.Fatalf("install disposable foreign ACL fixture: %v: %s", err, output)
		}
		p.Permit = false
		probe()
		if output, err := exec.CommandContext(t.Context(), "/bin/chmod", "-a", fixture.ace, fixture.path).CombinedOutput(); err != nil {
			t.Fatalf("retire disposable ACL fixture: %v: %s", err, output)
		}
	}
	p.Permit = true
	probe()
	stopped, err := svc.Stop(t.Context(), request.Ref)
	if err != nil || stopped.CancelRequestedAt == nil {
		t.Fatal("expected durable cancellation despite lost stop reply", err)
	}
	p.Permit = false
	probe()
}
