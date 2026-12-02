package lima

import (
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestPreparedReceiptRejectsAlteredRuntimeProof(t *testing.T) {
	request := launchFixture(t).Request
	request.Kind = contracts.KindCodexSmoke
	request.ProfileSHA256 = NativeProfileSHA256()
	request.Prepared = &contracts.PreparedProfile{
		ManifestSHA256: contracts.SHA256([]byte("prepared")), SubjectRevision: fixtureSubject, ConfigSHA256: fixtureConfig,
	}
	in, err := request.Invocation()
	if err != nil {
		t.Fatal(err)
	}
	v := map[string]string{
		"boot_id": request.BootID, "unit_name": in.UnitName, "request_digest": in.RequestDigest,
		"state": contracts.LaunchRunning, "invocation_id": "10000000000000000000000000000000",
		"profile_sha256": request.ProfileSHA256, "companion_unit": in.CompanionUnit(),
		"companion_invocation_id": "20000000000000000000000000000000", "companion_absent": "false",
		"prepared_manifest": request.Prepared.ManifestSHA256, "prepared_revision": fixtureSubject,
		"prepared_config": fixtureConfig, "prepared_verified": "true", "output": "unknown",
	}
	if _, err := observation(in, v, request.IssuedAt); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"prepared_manifest", "prepared_revision", "prepared_config", "prepared_verified"} {
		original := v[key]
		v[key] = "false"
		if _, err := observation(in, v, request.IssuedAt); err == nil {
			t.Fatalf("prepared evidence accepted drift in %s", key)
		}
		v[key] = original
	}
}
