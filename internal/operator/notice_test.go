//go:build darwin || linux

package operator

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func noticePair(t *testing.T) (*net.UnixConn, *net.UnixConn) {
	t.Helper()
	addr := &net.UnixAddr{Name: filepath.Join(socketDir(t), "notice.sock"), Net: "unix"}
	l, err := net.ListenUnix("unix", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	c, err := net.DialUnix("unix", nil, addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	s, err := l.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	for _, conn := range []*net.UnixConn{c, s} {
		if err := conn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	return c, s
}

func noticeFixture() NoticeBinding {
	return NoticeBinding{Installation: contracts.SHA256([]byte("installation")), Scope: contracts.Scope{ProjectID: "one", RepositoryID: "demo", SourceID: "native"}, Revision: contracts.SHA256([]byte("settings")), ServiceUID: 501, OperatorUID: 502}
}

func TestNoticePeerSeparation(t *testing.T) {
	c, s := noticePair(t)
	uid := uint32(os.Geteuid())
	for _, conn := range []*net.UnixConn{c, s} {
		if got, err := ReadPeerUID(conn); err != nil || got != uid {
			t.Fatal(got, err)
		}
	}
	b := noticeFixture()
	b.ServiceUID = uid
	b.OperatorUID = uid + 1
	if _, err := b.authenticate(s, true); err == nil {
		t.Fatal("same user as service accepted")
	}
	b.ServiceUID, b.OperatorUID = b.OperatorUID, b.ServiceUID
	if _, err := b.authenticate(c, false); err == nil {
		t.Fatal("same user as operator accepted")
	}
	if err := b.ServeNotice(s, func(string, bool) (NoticeView, error) { t.Fatal("unauthorized read"); return NoticeView{}, nil }); err == nil {
		t.Fatal("unverified peer")
	}
	for _, ids := range [][2]uint32{{1, 1}, {0, 2}, {1, 0}, {1, ^uint32(0)}} {
		b.ServiceUID, b.OperatorUID = ids[0], ids[1]
		if _, err := b.digest(); err == nil {
			t.Fatal(ids)
		}
	}
}

func TestNoticeFrames(t *testing.T) {
	digest, err := noticeFixture().digest()
	if err != nil {
		t.Fatal(err)
	}
	id := contracts.SHA256([]byte("hold"))
	for _, ack := range []string{"", id} {
		c, s := noticePair(t)
		done := make(chan error, 1)
		want := NoticeView{ID: id, Reason: "authority_unconfirmed", At: time.Now().UTC(), Acknowledged: ack != ""}
		go func() {
			defer s.Close()
			done <- serveNoticeFrame(s, digest, func(got string, _ bool) (NoticeView, error) {
				if got != ack {
					return NoticeView{}, errors.New("wrong notice")
				}
				return want, nil
			})
		}()
		view, err := exchangeNotice(c, digest, ack, false)
		if e := <-done; e != nil || err != nil || view != want {
			t.Fatal(e, err, view)
		}
	}
}

func TestRefuseNoticeBeforeLookup(t *testing.T) {
	b := noticeFixture()
	d, _ := b.digest()
	id := contracts.SHA256([]byte("hold"))
	frame := func(d, op, id string) string { raw, _ := json.Marshal(noticeRequest{d, op, id}); return string(raw) }
	good := frame(d, "ack", id)
	bad := []string{good + good, good + " ", strings.Repeat("a", 1025), frame(d, "resume", id), frame(d, "ack", ""), frame(d, "read", id), strings.Replace(good, "{", "{\"operation\":\"ack\",", 1)}
	for _, key := range []string{"installation", "repository", "revision", "operator", "service"} {
		x := b
		switch key {
		case "installation":
			x.Installation = id
		case "repository":
			x.Scope.RepositoryID = "other"
		case "revision":
			x.Revision = id
		case "operator":
			x.OperatorUID++
		case "service":
			x.ServiceUID += 2
		}
		changed, err := x.digest()
		if err != nil {
			t.Fatal(err)
		}
		bad = append(bad, frame(changed, "ack", id))
	}
	for _, raw := range bad {
		c, s := noticePair(t)
		if _, err := io.WriteString(c, raw); err != nil {
			t.Fatal(err)
		}
		if err := c.CloseWrite(); err != nil {
			t.Fatal(err)
		}
		if err := serveNoticeFrame(s, d, func(string, bool) (NoticeView, error) { t.Fatal("executed invalid request"); return NoticeView{}, nil }); err == nil {
			t.Fatal("accepted invalid request")
		}
	}
}

func TestNoticeRefusesPrivateDetails(t *testing.T) {
	d, _ := noticeFixture().digest()
	for _, failure := range []error{nil, errors.New("private service error")} {
		c, s := noticePair(t)
		if err := writeNoticeFrame(c, noticeRequest{Binding: d, Operation: "read"}); err != nil {
			t.Fatal(err)
		}
		if err := serveNoticeFrame(s, d, func(string, bool) (NoticeView, error) {
			return NoticeView{Reason: "private", At: time.Now().UTC(), ID: d}, failure
		}); err != errNotice {
			t.Fatal(err)
		}
		s.Close()
		if data, err := io.ReadAll(c); err != nil || len(data) != 0 {
			t.Fatal("unexpected response", err)
		}
	}
}

func TestRetainedFrameLimits(t *testing.T) {
	id := strings.Repeat("a", 64)
	trial := TrialNotice{Issue: ^uint64(0), Pull: ^uint64(0), Base: strings.Repeat("b", 128), Head: strings.Repeat("c", 128), Record: id, Policy: id, Evidence: id, Interventions: 96}
	v := NoticeView{Trial: &trial, ID: id, At: time.Now().UTC(), Reason: "trial_uncertain", Acknowledged: true}
	raw, err := json.Marshal(noticeReply{Request: id, View: v})
	if err != nil || len(raw) > 1024 || !v.ValidFor(id) {
		t.Fatal(err, len(raw))
	}
	for _, edit := range []func(*TrialNotice){
		func(x *TrialNotice) { x.Head = "../local" },
		func(x *TrialNotice) { x.Record = "private details" },
		func(x *TrialNotice) { x.Evidence = "" },
		func(x *TrialNotice) { x.Interventions = -1 },
		func(x *TrialNotice) { x.Pull = 0 },
	} {
		altered := trial
		edit(&altered)
		v.Trial = &altered
		if v.ValidFor(id) {
			t.Fatal("invalid retained detail")
		}
	}
}

func TestPublicationHistoryFrame(t *testing.T) {
	d := strings.Repeat("a", 64)
	max := ^uint64(0)
	refs := contracts.TrialReferences{Repository: contracts.PublicGitHubRepository{ID: max, Owner: strings.Repeat("a", 39), Name: strings.Repeat("b", 100)}, Application: max, Code: max, Security: max - 1}
	for i := range refs.Checks {
		refs.Checks[i] = strconv.FormatUint(max-uint64(i), 10)
	}
	trial := TrialNotice{Issue: max, Pull: max, Base: strings.Repeat("a", 128), Head: strings.Repeat("b", 128), Merged: strings.Repeat("c", 128), Record: d, Policy: d, Evidence: d, References: refs, Interventions: 96}
	v := NoticeView{Trial: &trial, ID: d, At: time.Now().UTC(), Reason: "trial_merged", ReadOnly: true}
	c, s := noticePair(t)
	if err := writeNoticeFrame(c, noticeReply{Request: d, View: v}); err != nil {
		t.Fatal(err)
	}
	var got noticeReply
	if err := readNoticeFrame(s, &got); err != nil || !got.View.ValidFor("") || *got.View.Trial != trial {
		t.Fatal(got, err)
	}
	if v.ValidFor(d) {
		t.Fatal("history accepted as acknowledgment")
	}
	for _, edit := range []func(*TrialNotice){
		func(x *TrialNotice) { x.References.Checks[5] = "" }, func(x *TrialNotice) { x.References.Checks[6] = x.References.Checks[0] },
		func(x *TrialNotice) { x.References.Repository.Name = ".." }, func(x *TrialNotice) { x.References.Code = x.References.Security },
		func(x *TrialNotice) { x.Merged = "private/path" }, func(x *TrialNotice) { x.References.Checks[6] = "+123" },
	} {
		altered := trial
		edit(&altered)
		v.Trial = &altered
		if v.ValidFor("") {
			t.Fatal("invalid evidence exported")
		}
	}
}
