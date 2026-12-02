package control

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"unicode/utf8"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

const maxInput = 64 * 1024

func loadJSON(path string, out any) error {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return contracts.WithCause(contracts.CodeInvalid, "input must be a regular file", err)
	}
	f, err := os.Open(path)
	if err != nil {
		return contracts.WithCause(contracts.CodeInvalid, "cannot open input file", err)
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return contracts.Reject(contracts.CodeInvalid, "input file changed while opening")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxInput+1))
	if err != nil || len(data) > maxInput || !utf8.Valid(data) {
		return contracts.Reject(contracts.CodeInvalid, "input must be readable UTF-8 within 64 KiB")
	}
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

func LoadEnrollment(path string) (contracts.Enrollment, error) {
	var e contracts.Enrollment
	if err := loadJSON(path, &e); err != nil {
		return e, err
	}
	return e, e.Validate(e.IssuedAt) // Read-only inspection remains possible after expiry.
}

func LoadManifest(path string) (contracts.Manifest, error) {
	var m contracts.Manifest
	err := loadJSON(path, &m)
	return m, err
}

func LoadReceipt(path string) (contracts.EnrollmentReceipt, error) {
	var r contracts.EnrollmentReceipt
	info, err := os.Lstat(path)
	if err != nil {
		return r, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return r, contracts.Reject(contracts.CodeInvalid, "enrollment receipt must be a private regular file")
	}
	if err := loadJSON(path, &r); err != nil {
		return r, err
	}
	if r.SchemaVersion != contracts.Version || !contracts.IsDigest(r.EnrollmentDigest) || r.NamespaceID == "" || r.WorkflowID == "" ||
		(r.State != "PENDING" && r.State != "ACTIVE") || (r.State == "ACTIVE" && r.RunID == "") {
		return r, contracts.Reject(contracts.CodeInvalid, "invalid enrollment receipt")
	}
	return r, nil
}

// createIntent durably reserves the one permitted bootstrap attempt before its RPC.
func createIntent(path string, r contracts.EnrollmentReceipt) (bool, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	writeErr := json.NewEncoder(f).Encode(r)
	err = errors.Join(writeErr, f.Sync(), f.Close(), syncDirectory(filepath.Dir(path)))
	return true, err
}

func saveReceipt(path string, r contracts.EnrollmentReceipt) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".enrollment-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	writeErr := json.NewEncoder(f).Encode(r)
	if err := errors.Join(writeErr, f.Sync(), f.Close()); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	return syncDirectory(filepath.Dir(path))
}

func syncDirectory(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}
