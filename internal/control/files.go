package control

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
)

func LoadEnrollment(path string) (contracts.Enrollment, error) {
	var e contracts.Enrollment
	if err := jsoninput.Load(path, &e); err != nil {
		return e, err
	}
	return e, e.Validate(e.IssuedAt) // Read-only inspection remains possible after expiry.
}

func LoadManifest(path string) (contracts.Manifest, error) {
	var m contracts.Manifest
	err := jsoninput.Load(path, &m)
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
	if err := jsoninput.Load(path, &r); err != nil {
		return r, err
	}
	if r.SchemaVersion != contracts.Version || !contracts.IsDigest(r.EnrollmentDigest) || r.NamespaceID == "" || r.WorkflowID == "" ||
		(r.InstallationID != "" && !contracts.IsDigest(r.InstallationID)) ||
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
