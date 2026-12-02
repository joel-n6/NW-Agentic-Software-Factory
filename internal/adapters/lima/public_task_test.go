package lima

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestPublicTaskTransportPreservesLegacyRecoveryIdentity(t *testing.T) {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		t.Skip("Lima transport runs on macOS arm64")
	}
	home := filepath.Join(t.TempDir(), "lima")
	if err := os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "limactl")
	if err := os.WriteFile(path, []byte("executable fixture bytes"), 0700); err != nil {
		t.Fatal(err)
	}
	legacyProfile := ReviewedNativeProfileSHA256()
	runner := Runner{LimaPath: path, LimaHome: home, Instance: "fixture",
		NativeProfileSHA256: legacyProfile, ReviewedGateway: true}
	legacy, err := runner.transport()
	if err != nil {
		t.Fatal(err)
	}
	oldRecipe := "native_gateway=true\nnative_reviewed_gateway=true\n" +
		"native_responder=$(cat <<'FACTORY_OFFLINE_PY'\n" + nativeResponder + "FACTORY_OFFLINE_PY\n)\n" +
		nativeRecipe + "\n" + guestRecipe
	wantID := "lima-" + contracts.SHA256([]byte(legacy.home + "\x00" + runner.Instance + "\x00" + legacy.binaryDigest +
		"\x00" + contracts.SHA256([]byte(oldRecipe))))[:32]
	if legacy.id != wantID || legacy.recipe != oldRecipe ||
		legacy.nativeProfile != "4a10b297f8c1d3cdc3b1ab4b205bc7fbdc1e1b658134a97725b3d8bf4565522d" {
		t.Fatal("legacy reviewed launch identity or recipe changed")
	}

	manual := launchFixture(t).Request
	digest := contracts.SHA256([]byte("fixture pin"))
	manual.Kind = contracts.KindPublicTaskCodex
	manual.PolicySHA256 = digest
	manual.Prepared = &contracts.PreparedProfile{ManifestSHA256: digest, SubjectRevision: "base", ConfigSHA256: digest}
	manual.ProfileSHA256 = PublicTaskNativeProfileSHA256()
	if err := runner.ValidateLaunchTransport(manual); err == nil {
		t.Fatal("public task could use the legacy reviewed live route")
	}
	runner.NativeProfileSHA256 = manual.ProfileSHA256
	runner.PublicTaskGateway, runner.ReviewedGateway = true, false
	public, err := runner.transport()
	if err != nil || public.id == legacy.id || public.recipe == legacy.recipe || public.nativeProfile == legacy.nativeProfile {
		t.Fatalf("public task did not use a distinct measured adapter: %v", err)
	}
	if err := runner.ValidateLaunchTransport(manual); err != nil {
		t.Fatal(err)
	}
	manual.Kind, manual.ProfileSHA256 = contracts.KindReviewedCodex, legacyProfile
	if err := runner.ValidateLaunchTransport(manual); err == nil {
		t.Fatal("public task route accepted legacy live request")
	}
}
