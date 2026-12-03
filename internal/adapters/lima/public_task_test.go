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
	if public.nativeProfile != "bc36cc4235ed0997e4088b74d4d307a9e58ae091d8946ef1f08ed6f5a2f0cbf7" {
		t.Fatal("existing Sol public task profile changed")
	}
	if err := runner.ValidateLaunchTransport(manual); err != nil {
		t.Fatal(err)
	}
	manual.Kind, manual.ProfileSHA256 = contracts.KindReviewedCodex, legacyProfile
	if err := runner.ValidateLaunchTransport(manual); err == nil {
		t.Fatal("public task route accepted legacy live request")
	}

	luna := launchFixture(t).Request
	luna.Kind, luna.ProfileSHA256 = contracts.KindPublicTaskCodex, PublicTaskNativeProfileFor(contracts.PublicTaskLunaModel)
	luna.PolicySHA256 = digest
	luna.Prepared = &contracts.PreparedProfile{ManifestSHA256: digest, SubjectRevision: "base", ConfigSHA256: lunaFixtureConfig}
	luna.PublicTask = &contracts.PublicTaskInput{Model: contracts.PublicTaskLunaModel}
	if err := runner.ValidateLaunchTransport(luna); err == nil {
		t.Fatal("a Sol public task transport accepted Luna")
	}
	runner.PublicTaskModel, runner.NativeProfileSHA256 = contracts.PublicTaskLunaModel, luna.ProfileSHA256
	lunaTransport, err := runner.transport()
	if err != nil || lunaTransport.id == public.id || lunaTransport.nativeProfile == public.nativeProfile {
		t.Fatalf("Luna did not use a distinct measured transport: %v", err)
	}
	if err := runner.ValidateLaunchTransport(luna); err != nil {
		t.Fatal(err)
	}
	if !PreparedModelMatches(lunaFixtureConfig, contracts.PublicTaskLunaModel) ||
		PreparedModelMatches(fixtureConfig, contracts.PublicTaskLunaModel) {
		t.Fatal("Luna accepted the wrong compiled model")
	}

	funded := runner
	funded.PublicTaskGateway, funded.FundedPublicTaskGateway = false, true
	funded.NativeProfileSHA256 = FundedPublicTaskNativeProfileSHA256()
	fundedTransport, err := funded.transport()
	if err != nil || fundedTransport.id == lunaTransport.id || fundedTransport.recipe == lunaTransport.recipe ||
		fundedTransport.nativeProfile == lunaTransport.nativeProfile {
		t.Fatalf("funded Luna reused the synthetic runner identity or recipe: %v", err)
	}
	request := luna
	request.Ref.StepID, request.Ref.AttemptID, request.Ref.LaunchID = "builder", "one", "public-file"
	request.FixtureSeconds = 0
	request.ProfileSHA256 = funded.NativeProfileSHA256
	const before = "print(0)\n"
	request.PublicTask = &contracts.PublicTaskInput{
		Model: contracts.PublicTaskLunaModel, FundedPublicTask: true, Preimage: before,
		Task: contracts.PublicFileTask{SchemaVersion: contracts.Version, File: "calculation.py",
			Instructions: "Correct the calculation.", PreimageSHA256: contracts.SHA256([]byte(before)), CheckSHA256: digest},
	}
	if err := funded.ValidateLaunchTransport(request); err != nil {
		t.Fatalf("exact funded request was refused: %v", err)
	}
	if runner.ValidateLaunchTransport(request) == nil || funded.ValidateLaunchTransport(luna) == nil {
		t.Fatal("funded and synthetic Luna transports accepted one another's requests")
	}
	mixed := funded
	mixed.PublicTaskGateway = true
	if _, err := mixed.transport(); err == nil {
		t.Fatal("worker accepted two gateway modes")
	}
	wrong := request
	wrong.Ref.AttemptID = "two"
	if funded.ValidateLaunchTransport(wrong) == nil {
		t.Fatal("funded worker accepted a subsequent attempt")
	}

	runner.PublicTaskGateway, runner.ReviewedGateway = false, true
	if _, err := runner.transport(); err == nil {
		t.Fatal("paid clamp configuration accepted a Luna selection")
	}

}
