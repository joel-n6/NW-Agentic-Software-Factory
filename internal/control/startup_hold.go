package control

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
)

// Record the first pre-admission stop for an enrolled scope and revision.
// The record is diagnostic only. Neither it nor its absence can admit work.
type startupHold struct {
	Stage    string          `json:"stage"`
	Scope    contracts.Scope `json:"scope"`
	Revision string          `json:"settings_revision"`
	At       time.Time       `json:"at"`
	Reason   string          `json:"reason"`
	Action   string          `json:"next_action"`
}

func newStartupHold(c trialController, at time.Time, cause error) startupHold {
	hold := startupHold{Stage: "startup_held", Scope: c.Scope, Revision: c.Revision, At: at,
		Reason: "preflight_unavailable", Action: "Check service identities, connectivity and the original journal before retrying preflight."}
	if errors.Is(cause, providerconfig.ErrDenied) || errors.Is(cause, providerconfig.ErrConflict) {
		hold.Reason = "authority_unconfirmed"
		hold.Action = "Check the current grant and settings revision. Do not reuse a revoked admission."
	}
	return hold
}

func recordStartupHold(home string, c trialController, output io.Writer, cause error) error {
	if c.Scope.Validate() != nil || !contracts.IsDigest(c.Revision) {
		return providerconfig.ErrInvalid
	}
	hold := newStartupHold(c, time.Now().UTC(), cause)
	scope, err := contracts.Digest(c.Scope)
	if err != nil {
		return err
	}
	root, err := privateInstallRoot(home)
	if err != nil {
		return err
	}
	defer root.Close()
	name := "startup-" + scope + "-" + c.Revision + ".json"
	created, err := linkStartupRecord(root, name, hold)
	if err != nil {
		return err
	}
	if !created {
		_, err := readStartupNotice(root, c)
		return err
	}
	return json.NewEncoder(output).Encode(hold)
}

// Only the service constructs filenames and values. A concurrent creator
// must finish syncing the same directory before reporting a durable result.
func linkStartupRecord(root *os.Root, name string, value any) (bool, error) {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return false, err
	}
	tmp := ".startup-" + hex.EncodeToString(nonce[:])
	file, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return false, err
	}
	defer root.Remove(tmp)
	if err := errors.Join(json.NewEncoder(file).Encode(value), file.Sync(), file.Close()); err != nil {
		return false, err
	}
	// Link only complete bytes. Concurrent starts must never replace evidence
	// or emit a second decision for this same revision.
	if err := root.Link(tmp, name); err != nil {
		if !errors.Is(err, os.ErrExist) {
			return false, err
		}
		return false, syncReleaseDirectory(root, ".")
	}
	return true, syncReleaseDirectory(root, ".")
}

// A pre-admission notice has no run, candidate or authority to resume.
// The controller supplies the current binding, never the caller.
type startupNotice struct {
	Hold         startupHold
	ID           string
	Acknowledged bool
}

var errNoStartupRecord = errors.New("no startup record")

func readStartupNotice(root *os.Root, c trialController) (startupNotice, error) {
	invalid := providerconfig.ErrInvalid
	if c.Scope.Validate() != nil || !contracts.IsDigest(c.Revision) {
		return startupNotice{}, invalid
	}
	scope, err := contracts.Digest(c.Scope)
	if err != nil {
		return startupNotice{}, invalid
	}
	name := "startup-" + scope + "-" + c.Revision + ".json"
	if _, err := root.Lstat(name); errors.Is(err, os.ErrNotExist) {
		return startupNotice{}, errNoStartupRecord
	}
	raw, err := readReleaseFile(root, name, 0600, 4096)
	var h startupHold
	if err != nil || jsoninput.Decode(raw, &h) != nil || h.At.IsZero() || h.At.Location() != time.UTC ||
		(h != newStartupHold(c, h.At, nil) && h != newStartupHold(c, h.At, providerconfig.ErrDenied)) {
		return startupNotice{}, invalid
	}
	canonical, err := json.Marshal(h)
	if err != nil || !bytes.Equal(raw, append(canonical, '\n')) {
		return startupNotice{}, invalid
	}
	notice := startupNotice{Hold: h, ID: contracts.SHA256(raw)}
	name = "seen-startup-" + notice.ID + ".json"
	if _, err := root.Lstat(name); errors.Is(err, os.ErrNotExist) {
		return notice, nil
	}
	ack, err := readReleaseFile(root, name, 0600, 128)
	if err != nil || string(ack) != "\""+notice.ID+"\"\n" {
		return startupNotice{}, invalid
	}
	notice.Acknowledged = true
	return notice, nil
}

// Invoke only after operator authentication. Receipt of a notification
// never removes the hold, edits the grant or starts a trial.
func acknowledgeStartupNotice(root *os.Root, c trialController, id string) error {
	notice, err := readStartupNotice(root, c)
	if err != nil {
		return err
	}
	if notice.ID != id {
		return providerconfig.ErrConflict
	}
	if _, err := linkStartupRecord(root, "seen-startup-"+notice.ID+".json", notice.ID); err != nil {
		return err
	}
	current, err := readStartupNotice(root, c)
	if err != nil || current.ID != id || !current.Acknowledged {
		return providerconfig.ErrInvalid
	}
	return nil
}
