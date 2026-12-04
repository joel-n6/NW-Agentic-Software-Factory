package spend

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"golang.org/x/sys/unix"
)

func TestLoadPinnedPendingEnrollmentMetadataBindsPrivateBytes(t *testing.T) {
	_, pool := testPool(t, 100)
	grant, _ := testGrant(pool, 1, 10)
	_, _, enrollment := pendingWorker(t, grant, pendingRunner{})
	data, err := json.MarshalIndent(enrollment, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, '\n')
	path := filepath.Join(t.TempDir(), "enrollment.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	hash := contracts.SHA256(data)
	if loaded, err := LoadPinnedPendingEnrollmentMetadata(path, hash); err != nil || loaded.Worker != enrollment.Worker || loaded.Terms != enrollment.Terms {
		t.Fatalf("exact private enrollment could not be loaded: %v", err)
	}
	_, err = LoadPinnedPendingEnrollmentMetadata(path, contracts.SHA256(data[:len(data)-1]))
	var coded *contracts.Error
	if !errors.As(err, &coded) || coded.Code != contracts.CodeConflict {
		t.Fatalf("a whitespace-only byte change should conflict: %v", err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadPinnedPendingEnrollmentMetadata(path, hash); err == nil || PricingEvidenceUnavailable(err) {
		t.Fatalf("a readable file with invalid permissions must still be rejected: %v", err)
	}
}

func TestDecodePrivatePinnedPreservesReadFailure(t *testing.T) {
	for _, failure := range []string{"stat", "read"} {
		t.Run(failure, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "enrollment.json")
			file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			if failure == "stat" {
				if err := file.Close(); err != nil {
					t.Fatal(err)
				}
			}
			var enrollment PendingEnrollment
			err = decodePrivatePinned(file, contracts.SHA256([]byte("{}")), &enrollment)
			if !PricingEvidenceUnavailable(err) || !errors.Is(err, errPricingRead) {
				t.Fatalf("expected an unavailable pricing observation, got %v", err)
			}
		})
	}
}

func TestPricingPathErrorsSeparateUnavailableFromInvalid(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want error
	}{
		{unix.ENOENT, os.ErrNotExist},
		{unix.EACCES, os.ErrPermission},
		{unix.EIO, errPricingRead},
		{unix.ENOTDIR, errPricingPath},
		{unix.ELOOP, errPricingPath},
		{unix.EINVAL, errPricingPath},
		{unix.ENAMETOOLONG, errPricingPath},
	} {
		t.Run(tc.err.Error(), func(t *testing.T) {
			got := pricingPathError(&os.PathError{Op: "open", Path: "private-test-input", Err: tc.err})
			if !errors.Is(got, tc.want) || PricingEvidenceUnavailable(got) != (tc.want != errPricingPath) {
				t.Fatalf("unexpected file observation: %v", got)
			}
		})
	}
}
