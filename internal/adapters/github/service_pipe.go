package github

import (
	"bufio"
	"context"
	"encoding/json/v2"
	"io"
	"net/http"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// The installed reader runs directly from its protected location so Keychain
// sees the enrolled executable. Do not stage a copy or inherit user credentials.
const ReaderPath = "/Library/PrivilegedHelperTools/factory-evidence-reader"
const ReaderConfig = ReaderPath + ".json"

func protectedFile(path string) bool {
	st, e := os.Lstat(path)
	if e != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0022 != 0 || st.Size() > 128<<20 {
		return false
	}
	owner, ok := st.Sys().(*syscall.Stat_t)
	return ok && owner.Uid == 0
}

func InstalledReader() (ReaderBinding, error) {
	var b ReaderBinding
	if !protectedFile(ReaderConfig) || !protectedFile(ReaderPath) {
		return b, errReader
	}
	data, e := os.ReadFile(ReaderConfig)
	if e != nil || len(data) > 4096 || json.Unmarshal(data, &b, json.RejectUnknownMembers(true)) != nil || !b.valid() || b.ServiceUID != os.Geteuid() || b.ServiceUID != os.Getuid() {
		return b, errReader
	}
	bin, e := os.ReadFile(ReaderPath)
	if e != nil || contracts.SHA256(bin) != b.Reader.BinarySHA256 {
		return b, errReader
	}
	return b, nil
}

type readPipe struct {
	mu     sync.Mutex
	send   io.WriteCloser
	recv   *bufio.Reader
	output io.ReadCloser
	failed bool
}

func (p *readPipe) read(ctx context.Context, m readMessage, out any) (http.Header, string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.failed || ctx.Err() != nil {
		return nil, "service_reader_unavailable"
	}
	p.failed = true
	stop := context.AfterFunc(ctx, func() { p.output.Close() })
	defer stop()
	raw, e := json.Marshal(m)
	if e != nil {
		return nil, "service_reader_unavailable"
	}
	if _, e = p.send.Write(append(raw, '\n')); e != nil {
		return nil, "service_reader_unavailable"
	}
	line, e := p.recv.ReadSlice('\n')
	var result readResult
	if e != nil || ctx.Err() != nil || json.Unmarshal(line, &result) != nil || len(result.Data) > maxBody || json.Unmarshal(result.Data, out) != nil {
		return nil, "service_read_unconfirmed"
	}
	h := http.Header{}
	for _, v := range result.Links {
		h.Add("Link", v)
	}
	p.failed = false
	return h, ""
}

func WithServiceReader(ctx context.Context, repo contracts.PublicGitHubRepository, issue uint64, expected ServiceReader) (context.Context, func() error, error) {
	b, e := InstalledReader()
	if e != nil || b.Reader != expected || b.Repository != repo || b.Issue != issue {
		return ctx, nil, errReader
	}
	cmd := exec.Command(ReaderPath)
	cmd.Dir = "/"
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	in, e := cmd.StdinPipe()
	if e != nil {
		return ctx, nil, errReader
	}
	out, e := cmd.StdoutPipe()
	if e != nil {
		in.Close()
		return ctx, nil, errReader
	}
	if cmd.Start() != nil {
		in.Close()
		out.Close()
		return ctx, nil, errReader
	}
	closeReader := sync.OnceValue(func() error {
		in.Close()
		timer := time.AfterFunc(timeout+appCleanupTimeout+time.Second, func() { _ = cmd.Process.Kill() })
		defer timer.Stop()
		if cmd.Wait() != nil {
			return errReader
		}
		return nil
	})
	pipe := &readPipe{send: in, output: out, recv: bufio.NewReaderSize(out, maxBody+(64<<10))}
	r := reviewReader{root: "/repos/" + repo.Owner + "/" + repo.Name, service: pipe}
	var observed appRepository
	if _, why := r.get(ctx, r.root, &observed); why != "" || observed.Visibility != "public" || !exactPublicActiveAppRepository(observed, Target{Owner: repo.Owner, Repository: repo.Name, RepositoryID: repo.ID}, expected.App) {
		_ = closeReader()
		return ctx, nil, errReader
	}
	return context.WithValue(ctx, reviewReadKey{}, r), closeReader, nil
}
