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

type NoticeView struct {
	ID           string    `json:"id"`
	Reason       string    `json:"reason"`
	At           time.Time `json:"at"`
	Acknowledged bool      `json:"acknowledged"`
	ReadOnly     bool      `json:"read_only"`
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
	return contracts.IsDigest(v.ID) && (id == "" || (v.ID == id && v.Acknowledged)) &&
		(v.Reason == "authority_unconfirmed" || v.Reason == "preflight_unavailable") && !v.At.IsZero() && v.At.Location() == time.UTC
}

// One canonical JSON frame per direction. Require EOF before executing any
// request, so a valid prefix followed by a second command has no effect.
func readNoticeFrame(c *net.UnixConn, dst any) error {
	const limit = 1024
	raw, err := io.ReadAll(io.LimitReader(c, limit+1))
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
	if err != nil || len(raw) > 1024 {
		return errNotice
	}
	n, err := c.Write(raw)
	if err != nil || n != len(raw) || c.CloseWrite() != nil {
		return errNotice
	}
	return nil
}

// ServeNotice handles one connection from the dedicated exception socket.
// The callback reads the enrolled hold or acknowledges its exact digest.
// Failures close the stream without returning any service error text.
func (b NoticeBinding) ServeNotice(c *net.UnixConn, lookup func(string) (NoticeView, error)) error {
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

func serveNoticeFrame(c *net.UnixConn, digest string, lookup func(string) (NoticeView, error)) error {
	var req noticeRequest
	if readNoticeFrame(c, &req) != nil || req.Binding != digest ||
		!(req.Operation == "read" && req.ID == "" || req.Operation == "ack" && contracts.IsDigest(req.ID)) {
		return errNotice
	}
	hash, err := contracts.Digest(req)
	if err != nil {
		return errNotice
	}
	view, err := lookup(req.ID)
	if errors.Is(err, ErrNoStartupNotice) && req.Operation == "read" && view == (NoticeView{}) {
		return writeNoticeFrame(c, noticeReply{Request: hash, Empty: true})
	}
	if err != nil || !view.ValidFor(req.ID) {
		return errNotice
	}
	return writeNoticeFrame(c, noticeReply{Request: hash, View: view})
}

// Notice uses only the configured socket. An empty ID reads the current
// notice. A nonempty ID acknowledges delivery of exactly that notice.
func (b NoticeBinding) Notice(ctx context.Context, path, id string) (NoticeView, error) {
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
	return exchangeNotice(c, digest, id)
}

func exchangeNotice(c *net.UnixConn, digest, id string) (NoticeView, error) {
	req := noticeRequest{Binding: digest, Operation: "read", ID: id}
	if id != "" {
		req.Operation = "ack"
	}
	hash, err := contracts.Digest(req)
	var response noticeReply
	if err != nil || writeNoticeFrame(c, req) != nil || readNoticeFrame(c, &response) != nil || response.Request != hash {
		return NoticeView{}, errNotice
	}
	if response.Empty && id == "" && response.View == (NoticeView{}) {
		return NoticeView{}, ErrNoStartupNotice
	}
	if response.Empty || !response.View.ValidFor(id) {
		return NoticeView{}, errNotice
	}
	return response.View, nil
}
