package providerconfig

import (
	"errors"
	"os"
	"testing"
)

func TestReadinessTracksOnlyCurrentSavedRevision(t *testing.T) {
	path := t.TempDir()
	if err := os.Chmod(path, 0700); err != nil {
		t.Fatal(err)
	}
	config := Empty()
	config.Connections = []Connection{{ID: "fixture", RouteID: SyntheticRoute, Enabled: true}}
	saved, err := Save(t.Context(), path, "", config)
	if err != nil {
		t.Fatal(err)
	}
	report, err := Check(t.Context(), path, saved.Revision, "fixture")
	if err != nil || report.Revision != saved.Revision || report.LocalStatus != "fixture-no-credential" || report.CheckedAt.IsZero() {
		t.Fatalf("unexpected readiness: %#v %v", report, err)
	}
	config.Connections[0].Enabled = false
	updated, err := Save(t.Context(), path, saved.Revision, config)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Check(t.Context(), path, saved.Revision, "fixture"); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale readiness accepted: %v", err)
	}
	report, err = Check(t.Context(), path, updated.Revision, "fixture")
	if err != nil || report.LocalStatus != "disabled" {
		t.Fatalf("disabled readiness: %#v %v", report, err)
	}
	if _, err := Check(t.Context(), path, updated.Revision, "foreign"); !errors.Is(err, ErrDenied) {
		t.Fatalf("unknown connection accepted: %v", err)
	}
}
