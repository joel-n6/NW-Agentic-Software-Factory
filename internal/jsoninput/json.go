// Package jsoninput reads bounded, unambiguous versioned factory contracts.
package jsoninput

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"unicode/utf8"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"golang.org/x/sys/unix"
)

// MaxBytes bounds both file inputs and Git-sourced JSON contracts.
const MaxBytes = contracts.MaxJSONDocumentBytes

// MaxDraftRepairBytes allows bounded copies of the enrolled file, draft
// preimage and owner correction, including JSON's six-byte HTML escapes.
const MaxDraftRepairBytes = 256 * 1024

// Load reads a stable regular file and decodes one unambiguous JSON contract.
func Load(path string, out any) error {
	return load(path, "", out)
}

// LoadPinned verifies the reviewed file bytes before decoding the contract.
func LoadPinned(path, sha256 string, out any) error {
	if !contracts.IsDigest(sha256) {
		return contracts.Reject(contracts.CodeInvalid, "input requires a reviewed SHA-256 digest")
	}
	return load(path, sha256, out)
}

// LoadLaunchRequest keeps the ordinary file limit and recognizes the larger
// reviewed native request only when it carries a draft correction.
func LoadLaunchRequest(path string, out *contracts.LaunchRequest) error {
	return loadDraftRepair(path, out, func() bool { return IsDraftRepairTask(out.PublicTask) })
}

// LoadPublicTask reads the approved prompt input used to bind the spend grant.
func LoadPublicTask(path string, out *contracts.PublicTaskInput) error {
	return loadDraftRepair(path, out, func() bool { return IsDraftRepairTask(out) })
}

func IsDraftRepairTask(task *contracts.PublicTaskInput) bool {
	return task != nil && task.Repair != nil && task.Repair.Reason == contracts.RepairDraftFeedback
}

func loadDraftRepair(path string, out any, isDraftRepair func() bool) error {
	data, err := readUTF8(path, MaxDraftRepairBytes)
	if err != nil {
		return err
	}
	return DecodeDraftRepair(data, out, isDraftRepair)
}

func load(path, sha256 string, out any) error {
	data, err := ReadUTF8(path)
	if err != nil {
		return err
	}
	if sha256 != "" && contracts.SHA256(data) != sha256 {
		return contracts.Reject(contracts.CodeConflict, "input differs from the reviewed SHA-256 digest")
	}
	return Decode(data, out)
}

// ReadUTF8 reads a bounded, regular input file without following a final symlink.
// It preserves the exact bytes for contracts that bind text rather than decoded JSON.
func ReadUTF8(path string) ([]byte, error) {
	return readUTF8(path, MaxBytes)
}

func readUTF8(path string, limit int) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, contracts.WithCause(contracts.CodeInvalid, "input must be a regular file", err)
	}
	// A file may be replaced between Lstat and open. Refuse a substituted
	// symlink, and do not block if it became a FIFO before the same-file check.
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, contracts.WithCause(contracts.CodeInvalid, "cannot open input file", err)
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return nil, contracts.Reject(contracts.CodeInvalid, "input file changed while opening")
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil || len(data) > limit || !utf8.Valid(data) {
		if limit == MaxBytes {
			return nil, contracts.Reject(contracts.CodeInvalid, "input must be readable UTF-8 within 64 KiB")
		}
		return nil, contracts.Reject(contracts.CodeInvalid, "input must be readable UTF-8 within the draft repair limit")
	}
	return data, nil
}

// Decode rejects ambiguous routing keys, incompatible fields, and trailing values.
func Decode(data []byte, out any) error {
	return DecodeBounded(data, out, MaxBytes)
}

// DecodeBounded uses the same strict decoder for an independently bounded document.
func DecodeBounded(data []byte, out any, limit int) error {
	if len(data) > limit || !utf8.Valid(data) {
		return contracts.Reject(contracts.CodeInvalid, fmt.Sprintf("input must be UTF-8 within %d KiB", limit/1024))
	}
	return decode(data, out)
}

// DecodeDraftRepair accepts the wider envelope only after its caller
// establishes that the decoded input belongs to a draft repair.
func DecodeDraftRepair(data []byte, out any, isDraftRepair func() bool) error {
	if len(data) <= MaxBytes {
		return Decode(data, out)
	}
	if len(data) > MaxDraftRepairBytes || !utf8.Valid(data) {
		return contracts.Reject(contracts.CodeInvalid, "input must be UTF-8 within the draft repair limit")
	}
	if err := decode(data, out); err != nil {
		return err
	}
	if !isDraftRepair() {
		return contracts.Reject(contracts.CodeInvalid, "input must be UTF-8 within 64 KiB")
	}
	return nil
}

func decode(data []byte, out any) error {
	// Reject duplicate keys before decoding: last-key-wins routing is ambiguous.
	tokens := json.NewDecoder(bytes.NewReader(data))
	if err := uniqueObjectKeys(tokens); err != nil {
		return contracts.WithCause(contracts.CodeInvalid, "invalid or ambiguous JSON", err)
	}
	if _, err := tokens.Token(); !errors.Is(err, io.EOF) {
		return contracts.Reject(contracts.CodeInvalid, "input has trailing JSON")
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(out); err != nil {
		return contracts.WithCause(contracts.CodeInvalid, "input does not match its versioned contract", err)
	}
	return nil
}

func uniqueObjectKeys(d *json.Decoder) error {
	t, err := d.Token()
	if err != nil {
		return err
	}
	switch t {
	case json.Delim('{'):
		keys := map[string]bool{}
		for d.More() {
			k, err := d.Token()
			if err != nil {
				return err
			}
			key, ok := k.(string)
			if !ok || keys[key] || !canonicalKey(key) {
				return errors.New("duplicate or non-canonical object key")
			}
			keys[key] = true
			if err := uniqueObjectKeys(d); err != nil {
				return err
			}
		}
		_, err = d.Token()
	case json.Delim('['):
		for d.More() {
			if err := uniqueObjectKeys(d); err != nil {
				return err
			}
		}
		_, err = d.Token()
	}
	return err
}

func canonicalKey(key string) bool {
	if key == "" {
		return false
	}
	for _, c := range key {
		if c != '_' && (c < 'a' || c > 'z') && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}
