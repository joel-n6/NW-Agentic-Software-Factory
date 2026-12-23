package providerconfig

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"golang.org/x/sys/unix"
)

// The snapshot's opaque revision commits to this record. Only records reachable
// from providers.json were published. Never use these records for admission.
type SettingsRecord struct {
	Version      int                `json:"version"`
	Nonce        string             `json:"nonce"`
	At           time.Time          `json:"at"`
	Previous     string             `json:"previous_revision,omitempty"`
	ConfigDigest string             `json:"config_sha256"`
	Before       Involvement        `json:"previous_installation,omitempty"`
	Installation Involvement        `json:"installation,omitempty"`
	Repositories []PreferenceRecord `json:"repositories,omitempty"`
}

type PreferenceRecord struct {
	Scope          contracts.Scope `json:"scope"`
	Removed        bool            `json:"removed,omitempty"`
	Before         Involvement     `json:"previous_choices,omitempty"`
	PreviousPolicy string          `json:"previous_policy_sha256,omitempty"`
	Choices        Involvement     `json:"choices,omitempty"`
	Policy         string          `json:"policy_sha256,omitempty"`
	PreviousEditor string          `json:"previous_editor,omitempty"`
	// Applies only to the policy change, never to the preview preferences.
	ApprovalDigest string `json:"policy_approval_sha256,omitempty"`
}

const historyLimit = 4 * maxBytes

func historyName(revision string) string { return "settings-history-" + revision + ".json" }

func recordSettings(ctx context.Context, root *os.Root, old Snapshot, next Config, approvals []PolicyApproval, nonce string) (string, error) {
	digest, err := contracts.Digest(next)
	if err != nil {
		return "", err
	}
	entry := SettingsRecord{Version: 1, Nonce: nonce, At: time.Now().UTC(), Previous: old.Revision, ConfigDigest: digest, Before: old.Config.Involvement, Installation: next.Involvement}
	rows := map[contracts.Scope]int{}
	for _, repo := range next.Repositories {
		row := PreferenceRecord{Scope: repo.Scope, Choices: repo.Involvement}
		if repo.Release != nil {
			row.Policy, err = contracts.Digest(repo.Release)
			if err != nil {
				return "", err
			}
		}
		rows[repo.Scope] = len(entry.Repositories)
		entry.Repositories = append(entry.Repositories, row)
	}
	for _, repo := range old.Config.Repositories {
		idx, ok := rows[repo.Scope]
		if !ok {
			idx = len(entry.Repositories)
			entry.Repositories = append(entry.Repositories, PreferenceRecord{Scope: repo.Scope, Removed: true})
		}
		row := &entry.Repositories[idx]
		row.Before = repo.Involvement
		if repo.Release == nil {
			continue
		}
		row.PreviousPolicy, err = contracts.Digest(repo.Release)
		if err != nil {
			return "", err
		}
		if repo.Release.PolicyEditor == nil {
			continue
		}
		row.PreviousEditor = repo.Release.PolicyEditor.Principal
		for _, approval := range approvals {
			if approval.Scope == repo.Scope {
				row.ApprovalDigest = contracts.SHA256([]byte(approval.Signature))
			}
		}
	}
	raw, err := json.Marshal(entry)
	if err != nil || len(raw) > historyLimit {
		return "", ErrInvalid
	}
	revision := contracts.SHA256(raw)
	if err := writePrivate(ctx, root, historyName(revision), raw); err != nil {
		return "", err
	}
	return revision, nil
}

type SettingsHistory struct {
	Current     string           `json:"current_revision"`
	Entries     []SettingsRecord `json:"newest_first"`
	Unavailable string           `json:"unavailable_revision,omitempty"`
	Older       string           `json:"older_revision,omitempty"`
}

// Read only the chain selected by the current snapshot. A missing older record
// can be a legacy save or a partial restore. Never call either a complete audit.
func History(path string) (SettingsHistory, error) {
	root, err := openRoot(path)
	if err != nil {
		return SettingsHistory{}, err
	}
	defer root.Close()
	current, err := load(root)
	if err != nil {
		return SettingsHistory{}, err
	}
	result := SettingsHistory{Current: current.Revision, Entries: []SettingsRecord{}}
	revision := current.Revision
	for revision != "" && len(result.Entries) < 10 {
		row, err := readSettingsRecord(root, revision)
		if errors.Is(err, os.ErrNotExist) {
			result.Unavailable = revision
			return result, nil
		}
		if err != nil {
			return SettingsHistory{}, err
		}
		if revision == current.Revision {
			digest, err := contracts.Digest(current.Config)
			if err != nil || digest != row.ConfigDigest {
				return SettingsHistory{}, ErrInvalid
			}
		}
		result.Entries = append(result.Entries, row)
		revision = row.Previous
	}
	result.Older = revision
	return result, nil
}

func readSettingsRecord(root *os.Root, revision string) (SettingsRecord, error) {
	var entry SettingsRecord
	if !contracts.IsDigest(revision) {
		return entry, ErrInvalid
	}
	file, err := root.OpenFile(historyName(revision), os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return entry, err
	}
	defer file.Close()
	if !privateFile(file) {
		return entry, ErrInvalid
	}
	raw, err := io.ReadAll(io.LimitReader(file, historyLimit+1))
	if err != nil || len(raw) > historyLimit || contracts.SHA256(raw) != revision ||
		jsoninput.DecodeBounded(raw, &entry, historyLimit) != nil || entry.Version != 1 ||
		!contracts.IsDigest(entry.Nonce) || !contracts.IsDigest(entry.ConfigDigest) ||
		(entry.Previous != "" && !contracts.IsDigest(entry.Previous)) {
		return SettingsRecord{}, ErrInvalid
	}
	return entry, nil
}
