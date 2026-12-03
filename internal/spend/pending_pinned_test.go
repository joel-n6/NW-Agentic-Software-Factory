package spend

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestLoadPinnedPendingEnrollmentBindsPrivateBytes(t *testing.T) {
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
	if loaded, err := LoadPinnedPendingEnrollment(path, hash); err != nil || loaded.Worker != enrollment.Worker || loaded.Terms != enrollment.Terms {
		t.Fatalf("exact private enrollment could not be loaded: %v", err)
	}
	_, err = LoadPinnedPendingEnrollment(path, contracts.SHA256(data[:len(data)-1]))
	var coded *contracts.Error
	if !errors.As(err, &coded) || coded.Code != contracts.CodeConflict {
		t.Fatalf("a whitespace-only byte change should conflict: %v", err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadPinnedPendingEnrollment(path, hash); err == nil {
		t.Fatal("a correct pin did not compensate for public read permissions")
	}
}
