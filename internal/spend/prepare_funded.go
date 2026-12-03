package spend

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/worker"
	"golang.org/x/sys/unix"
)

// FundedRequestProof reconstructs the outgoing request for an exact approved
// launch from its typed worker request. It does not confer spending authority.
type FundedRequestProof struct {
	Ref           contracts.LaunchRef  `json:"ref"`
	RequestSHA256 string               `json:"request_sha256"`
	Deadline      time.Time            `json:"deadline"`
	Projection    PublicTaskProjection `json:"projection"`
	Prompt        string               `json:"prompt"`
}

// ReviewFundedRequest requires the pinned funded profile independently of the
// caller-supplied launch and recomputes the semantic body from its public text.
func ReviewFundedRequest(launch contracts.LaunchRequest, expectedProfile string) (FundedRequestProof, error) {
	in, err := launch.Invocation()
	if err != nil {
		return FundedRequestProof{}, err
	}
	if launch.PublicTask == nil || !launch.PublicTask.FundedPublicTask || launch.ProfileSHA256 != expectedProfile {
		return FundedRequestProof{}, errors.New("funded request proof requires the exact initial funded Luna worker profile")
	}
	projection, err := ReviewPublicTask(*launch.PublicTask)
	if err != nil {
		return FundedRequestProof{}, err
	}
	return FundedRequestProof{Ref: launch.Ref, RequestSHA256: in.RequestDigest, Deadline: launch.Deadline,
		Projection: projection, Prompt: launch.PublicTask.Prompt()}, nil
}

// PrepareFundedEnrollment measures the reviewed release files and the approved
// worker journal and builds the exact spend terms. It neither initializes a
// pool nor reserves the installation budget.
func PrepareFundedEnrollment(releaseDir, workerState string, pool Pool, credentialSHA, expectedProfile string) (PendingEnrollment, error) {
	canonical, err := filepath.EvalSymlinks(releaseDir)
	if err != nil || canonical != releaseDir {
		return PendingEnrollment{}, errors.New("use the canonical private funded release directory")
	}
	root, err := privateRoot(releaseDir)
	if err != nil {
		return PendingEnrollment{}, err
	}
	defer root.Close()
	var launch contracts.LaunchRequest
	if err := loadSealedReleaseJSON(root, "task-launch.json", &launch); err != nil {
		return PendingEnrollment{}, err
	}
	task, err := ReviewFundedRequest(launch, expectedProfile)
	if err != nil {
		return PendingEnrollment{}, err
	}
	if !time.Now().Before(task.Deadline) {
		return PendingEnrollment{}, errors.New("funded worker request deadline has elapsed")
	}
	var basis FundedPublicTaskPriceBasis
	if err := loadSealedReleaseJSON(root, "task-price-basis.json", &basis); err != nil {
		return PendingEnrollment{}, err
	}
	routeFile, err := readSealedReleaseFile(root, "route.yaml")
	if err != nil {
		return PendingEnrollment{}, err
	}
	tlsPolicy, err := readSealedReleaseFile(root, "roots.pem")
	if err != nil {
		return PendingEnrollment{}, err
	}
	journal, err := worker.JournalID(workerState)
	if err != nil {
		return PendingEnrollment{}, err
	}
	evidence, err := contracts.Digest(basis)
	if err != nil {
		return PendingEnrollment{}, err
	}
	routeSHA := contracts.SHA256(routeFile)
	q := ReviewedQuote{
		SchemaVersion: version, HostRouteSHA256: routeSHA, TLSPeerPolicySHA256: contracts.SHA256(tlsPolicy),
		ProjectedRequestSHA256: task.Projection.RequestSHA256, PricingEvidenceSHA256: evidence, Model: basis.Model,
		MaxInputTokens: basis.MaxInputTokens, MaxOutputTokens: contracts.ReviewedOutputTokenLimit, Dispatches: 1,
		InputMicroUSDPerMillion: basis.InputMicroUSDPerMillion, CacheWriteMicroUSDPerMillion: basis.CacheWriteMicroUSDPerMillion,
		OutputMicroUSDPerMillion: basis.OutputMicroUSDPerMillion, ExpiresAt: task.Deadline,
	}
	amount, err := q.worstCaseFor(contracts.PublicTaskLunaModel)
	if err != nil {
		return PendingEnrollment{}, err
	}
	if pool.LimitMicroUSD != amount {
		return PendingEnrollment{}, fmt.Errorf("funded public task child pool limit must be %d micro-USD", amount)
	}
	quoteSHA, err := contracts.Digest(q)
	if err != nil {
		return PendingEnrollment{}, err
	}
	enrollment := PendingEnrollment{
		HostRouteSHA256: routeSHA,
		Worker: worker.DispatchBinding{
			StateRoot: workerState, JournalSHA256: journal, RequestSHA256: task.RequestSHA256,
		},
		Terms: Grant{
			SchemaVersion: version, Pool: pool, Launch: task.Ref, Route: route, Model: q.Model,
			CredentialSHA256: credentialSHA, PricingBasisSHA256: quoteSHA, WorstCaseMicroUSD: amount,
			NotBefore: launch.IssuedAt, ExpiresAt: task.Deadline,
		},
		Quote: &q,
		ReviewedFiles: &ReviewedRouteFiles{
			Route: filepath.Join(releaseDir, "route.yaml"), TLSPeerPolicy: filepath.Join(releaseDir, "roots.pem"),
		},
		FundedPublicTask: &FundedPublicTask{Projection: task.Projection, PriceBasis: basis},
	}
	if err := enrollment.validate(); err != nil {
		return PendingEnrollment{}, err
	}
	return enrollment, nil
}

func readSealedReleaseFile(root *os.Root, name string) ([]byte, error) {
	f, err := root.OpenFile(name, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, errors.New("cannot open sealed release input")
	}
	defer f.Close()
	return readSealedFile(f)
}

func loadSealedReleaseJSON(root *os.Root, name string, out any) error {
	raw, err := readSealedReleaseFile(root, name)
	if err != nil {
		return err
	}
	return jsoninput.Decode(raw, out)
}
