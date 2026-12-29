package operator

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
)

// NoticeBinding comes from the local installation, never the browser.
// No account IDs, paths or commands are accepted from the wire.
type NoticeBinding struct {
	Installation string          `json:"installation"`
	Scope        contracts.Scope `json:"scope"`
	Revision     string          `json:"settings_revision"`
	ServiceUID   uint32          `json:"service_uid"`
	OperatorUID  uint32          `json:"operator_uid"`
}

type TrialNotice struct {
	CIHold        contracts.TrialCIHold     `json:"ci_hold,omitzero"`
	References    contracts.TrialReferences `json:"references,omitzero"`
	Merged        string                    `json:"merged,omitempty"`
	Issue         uint64                    `json:"issue,string"`
	Pull          uint64                    `json:"pull,string,omitempty"`
	Base          string                    `json:"base"`
	Head          string                    `json:"head,omitempty"`
	Record        string                    `json:"record"`
	Policy        string                    `json:"policy,omitempty"`
	Evidence      string                    `json:"evidence,omitempty"`
	Interventions int                       `json:"interventions"`
}

var noticeRevision = regexp.MustCompile("^[0-9a-f]{1,128}$")

type NoticeView struct {
	Announce     bool         `json:"announce,omitempty"`
	Trial        *TrialNotice `json:"trial,omitempty"`
	ID           string       `json:"id"`
	Reason       string       `json:"reason"`
	At           time.Time    `json:"at"`
	Acknowledged bool         `json:"acknowledged"`
	ReadOnly     bool         `json:"read_only"`
}

type noticeRequest struct {
	Binding   string `json:"binding"`
	Operation string `json:"operation"`
	ID        string `json:"id"`
}

type noticeReply struct {
	Request string     `json:"request"`
	View    NoticeView `json:"view"`
	Empty   bool       `json:"empty,omitempty"`
}

// ErrNoStartupNotice distinguishes a verified empty inbox from loss of service.
var ErrNoStartupNotice = errors.New("no startup notice recorded")

var errNotice = errors.New("startup notice unavailable")

func (b NoticeBinding) digest() (string, error) {
	if b.ServiceUID == 0 || b.OperatorUID == 0 || b.ServiceUID == b.OperatorUID ||
		b.ServiceUID == ^uint32(0) || b.OperatorUID == ^uint32(0) ||
		!contracts.IsDigest(b.Installation) || !contracts.IsDigest(b.Revision) || b.Scope.Validate() != nil {
		return "", errNotice
	}
	return contracts.Digest(b)
}

func (b NoticeBinding) authenticate(c *net.UnixConn, server bool) (string, error) {
	local, remote := b.OperatorUID, b.ServiceUID
	if server {
		local, remote = remote, local
	}
	digest, err := b.digest()
	if err != nil || os.Geteuid() != int(local) || os.Getuid() != int(local) {
		return "", errNotice
	}
	peer, err := ReadPeerUID(c)
	if err != nil || peer != remote {
		return "", errNotice
	}
	return digest, nil
}

// Valid reports whether this installation can bind two distinct local identities.
func (b NoticeBinding) Valid() bool {
	_, err := b.digest()
	return err == nil
}

// ValidFor checks a read (empty ID) or a receipt of the exact requested notice.
func (v NoticeView) ValidFor(id string) bool {
	if !contracts.IsDigest(v.ID) || id != "" && (v.ID != id || !v.Acknowledged) || v.At.IsZero() || v.At.Location() != time.UTC {
		return false
	}
	t := v.Trial
	if t == nil {
		return v.Reason == "authority_unconfirmed" || v.Reason == "preflight_unavailable"
	}
	if t.Issue == 0 || !noticeRevision.MatchString(t.Base) || !contracts.IsDigest(t.Record) || t.Interventions < 0 || (t.Pull == 0) != (t.Head == "") || t.Pull != 0 && (!noticeRevision.MatchString(t.Head) || t.Head == t.Base) {
		return false
	}
	if t.CIHold != (contracts.TrialCIHold{}) {
		return v.Reason == "trial_ci_hold" && t.CIHold.Valid() && t.Pull != 0 && t.Merged == "" && t.Interventions == 0 && t.Evidence == "" && t.Policy == "" && t.References == (contracts.TrialReferences{})
	}
	if t.References != (contracts.TrialReferences{}) && (!t.References.Valid() || t.Policy == "" || t.Pull == 0) {
		return false
	}
	if t.Merged != "" || v.Reason == "trial_merged" {
		return v.Reason == "trial_merged" && v.ReadOnly && !v.Announce && !v.Acknowledged && id == "" && noticeRevision.MatchString(t.Merged) && t.Merged != t.Base &&
			contracts.IsDigest(t.Evidence) && contracts.IsDigest(t.Policy) && t.References.Valid() && t.References.Checks[4] != "" && t.References.Checks[5] != "" && t.References.Checks[6] != ""
	}
	if t.Policy == "" && t.Evidence == "" {
		return v.Reason == "trial_interrupted" && t.Interventions == 0
	}
	if t.Pull == 0 || !contracts.IsDigest(t.Policy) || !contracts.IsDigest(t.Evidence) {
		return false
	}
	switch v.Reason {
	case "trial_paused", "trial_stopped", "trial_denied", "trial_uncertain", "trial_interrupted":
		return true
	}
	return false
}

// One canonical JSON frame per direction. Require EOF before executing any
// request, so a valid prefix followed by a second command has no effect.
func readNoticeFrame(c *net.UnixConn, dst any) error {
	limit := noticeFrameLimit(dst)
	raw, err := io.ReadAll(io.LimitReader(c, int64(limit)+1))
	if err != nil || len(raw) > limit || jsoninput.Decode(raw, dst) != nil {
		return errNotice
	}
	canonical, err := json.Marshal(dst)
	if err != nil || !bytes.Equal(raw, canonical) {
		return errNotice
	}
	return nil
}

func writeNoticeFrame(c *net.UnixConn, v any) error {
	raw, err := json.Marshal(v)
	if err != nil || len(raw) > noticeFrameLimit(v) {
		return errNotice
	}
	n, err := c.Write(raw)
	if err != nil || n != len(raw) || c.CloseWrite() != nil {
		return errNotice
	}
	return nil
}

// ServeNotice handles one connection from the dedicated exception socket.
// The callback separates announcement claims from explicit acknowledgments.
// Failures close the stream without returning any service error text.
func (b NoticeBinding) ServeNotice(c *net.UnixConn, lookup func(string, bool) (NoticeView, error)) error {
	if c == nil {
		return errNotice
	}
	defer c.Close()
	digest, err := b.authenticate(c, true)
	if err != nil || lookup == nil || c.SetDeadline(time.Now().Add(3*time.Second)) != nil {
		return errNotice
	}
	return serveNoticeFrame(c, digest, lookup)
}

func serveNoticeFrame(c *net.UnixConn, digest string, lookup func(string, bool) (NoticeView, error)) error {
	var req noticeRequest
	if readNoticeFrame(c, &req) != nil || req.Binding != digest ||
		!(req.Operation == "read" && req.ID == "" || (req.Operation == "ack" || req.Operation == "claim") && contracts.IsDigest(req.ID)) {
		return errNotice
	}
	hash, err := contracts.Digest(req)
	if err != nil {
		return errNotice
	}
	view, err := lookup(req.ID, req.Operation == "claim")
	if errors.Is(err, ErrNoStartupNotice) && req.Operation == "read" && view == (NoticeView{}) {
		return writeNoticeFrame(c, noticeReply{Request: hash, Empty: true})
	}
	if err != nil || !req.accepts(view) {
		return errNotice
	}
	return writeNoticeFrame(c, noticeReply{Request: hash, View: view})
}

// Notice uses only the configured socket. An empty ID reads the current
// notice. A nonempty ID identifies the exact announcement or acknowledgment.
func (b NoticeBinding) Notice(ctx context.Context, path, id string, claim bool) (NoticeView, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || (id != "" && !contracts.IsDigest(id)) {
		return NoticeView{}, errNotice
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
	if err != nil {
		return NoticeView{}, errNotice
	}
	defer conn.Close()
	c, ok := conn.(*net.UnixConn)
	if !ok {
		return NoticeView{}, errNotice
	}
	digest, err := b.authenticate(c, false)
	deadline, _ := ctx.Deadline()
	if err != nil || ctx.Err() != nil || c.SetDeadline(deadline) != nil {
		return NoticeView{}, errNotice
	}
	return exchangeNotice(c, digest, id, claim)
}

func exchangeNotice(c *net.UnixConn, digest, id string, claim bool) (NoticeView, error) {
	req := noticeRequest{Binding: digest, Operation: "read", ID: id}
	if id != "" {
		req.Operation = "ack"
	}
	if claim {
		if !contracts.IsDigest(id) {
			return NoticeView{}, errNotice
		}
		req.Operation = "claim"
	}
	hash, err := contracts.Digest(req)
	var response noticeReply
	if err != nil || writeNoticeFrame(c, req) != nil || readNoticeFrame(c, &response) != nil || response.Request != hash {
		return NoticeView{}, errNotice
	}
	if response.Empty && id == "" && response.View == (NoticeView{}) {
		return NoticeView{}, ErrNoStartupNotice
	}
	if response.Empty || !req.accepts(response.View) {
		return NoticeView{}, errNotice
	}
	return response.View, nil
}

func (q noticeRequest) accepts(v NoticeView) bool {
	if q.Operation == "claim" {
		return v.ValidFor("") && v.ID == q.ID && !v.ReadOnly && !(v.Announce && v.Acknowledged)
	}
	return !v.Announce && v.ValidFor(q.ID)
}

// Requests and command replies stay at 1 KiB. Only the server's bounded
// public evidence projection can occupy the larger response frame.
func noticeFrameLimit(value any) int {
	switch value.(type) {
	case noticeReply, *noticeReply:
		return 2048
	}
	return 1024
}
