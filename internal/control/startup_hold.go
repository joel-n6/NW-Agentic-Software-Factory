package control

import (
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

func recordStartupHold(home string, c trialController, output io.Writer, cause error) error {
	if c.Scope.Validate() != nil || !contracts.IsDigest(c.Revision) {
		return providerconfig.ErrInvalid
	}
	hold := startupHold{Stage: "startup_held", Scope: c.Scope, Revision: c.Revision, At: time.Now().UTC(),
		Reason: "preflight_unavailable", Action: "Check service identities, connectivity and the original journal before retrying preflight."}
	if errors.Is(cause, providerconfig.ErrDenied) || errors.Is(cause, providerconfig.ErrConflict) {
		hold.Reason = "authority_unconfirmed"
		hold.Action = "Check the current grant and settings revision. Do not reuse a revoked admission."
	}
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
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	tmp := ".startup-" + hex.EncodeToString(nonce[:])
	file, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(tmp)
	if err := errors.Join(json.NewEncoder(file).Encode(hold), file.Sync(), file.Close()); err != nil {
		return err
	}
	// Link only complete bytes. Concurrent starts must never replace evidence
	// or emit a second decision for this same revision.
	if err := root.Link(tmp, name); err != nil {
		if !errors.Is(err, os.ErrExist) {
			return err
		}
		raw, e := readReleaseFile(root, name, 0600, 4096)
		var existing startupHold
		if e != nil || jsoninput.Decode(raw, &existing) != nil || existing.Stage != hold.Stage || existing.Scope != c.Scope || existing.Revision != c.Revision || existing.At.IsZero() || existing.Action == "" || existing.Reason == "" {
			return providerconfig.ErrInvalid
		}
		return nil
	}
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	if err := errors.Join(dir.Sync(), dir.Close()); err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(hold)
}
