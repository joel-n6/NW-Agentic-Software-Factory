package control

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/appsign"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/operator"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
)

const reviewHome = "/Library/Application Support/NW Agentic Software Factory/Review Service"

type trialController struct {
	RunControls  bool            `json:"run_controls,omitempty"`
	Scope        contracts.Scope `json:"scope"`
	Revision     string          `json:"settings_revision"`
	CLI          string          `json:"github_cli"`
	CLIHash      string          `json:"github_cli_sha256"`
	ObserverHash string          `json:"observer_sha256"`
	ServiceHash  string          `json:"service_sha256"`
	Publisher    appsign.Pin     `json:"publisher_signer"`
}

type trialReviewTiming struct {
	At       time.Time `json:"at"`
	Evidence string    `json:"evidence_sha256"`
}

type trialStages struct {
	guard   func(context.Context) error
	open    func(context.Context) (contracts.ReviewPullIdentity, error)
	observe func(context.Context, contracts.ReviewPullIdentity) error
	ready   func(context.Context) (string, error)
	decide  func(context.Context, string) (string, error)
	publish func(context.Context, string) error
	gate    func(context.Context, string) error
	merge   func(context.Context, string) (string, error)
	record  func(string, any) error
}

func (s trialStages) run(ctx context.Context) error {
	if err := s.guard(ctx); err != nil {
		return err
	}
	id, err := s.open(ctx)
	if err != nil {
		return err
	}
	if id.Validate() != nil {
		return errors.New("invalid PR identity")
	}
	if err = s.record("opened", id); err != nil {
		return err
	}
	if err = s.guard(ctx); err != nil {
		return err
	}
	if err = s.observe(ctx, id); err != nil {
		return err
	}
	if err = s.guard(ctx); err != nil {
		return err
	}
	proof, err := s.ready(ctx)
	if err != nil {
		return err
	}
	if !contracts.IsDigest(proof) {
		return errors.New("missing hosted evidence")
	}
	if err = s.record("review-ready", trialReviewTiming{At: time.Now().UTC(), Evidence: proof}); err != nil {
		return err
	}
	if err = s.guard(ctx); err != nil {
		return err
	}
	digest, err := s.decide(ctx, proof)
	if err != nil {
		return err
	}
	if !contracts.IsDigest(digest) {
		return errors.New("missing service decision")
	}
	if err = s.record("decision", digest); err != nil {
		return err
	}
	for _, role := range []string{"code", "security", "policy"} {
		if err = s.guard(ctx); err != nil {
			return err
		}
		if err = s.publish(ctx, role); err != nil {
			return err
		}
		if err = s.record(role, digest); err != nil {
			return err
		}
	}
	if err = s.guard(ctx); err != nil {
		return err
	}
	if err = s.gate(ctx, digest); err != nil {
		return err
	}
	if err = s.record("verified", digest); err != nil {
		return err
	}
	if err = s.guard(ctx); err != nil {
		return err
	}
	sha, err := s.merge(ctx, digest)
	if err != nil {
		return err
	}
	if sha == "" {
		return errors.New("empty merge receipt")
	}
	return s.record("merged", sha)
}

// Only root-installed, hash-pinned helpers receive a request. No issue data
// supplies executable names, flags, credentials or environment variables.
func trialHelper(ctx context.Context, name, pin, op, path string, dst any) error {
	return trialHelperInput(ctx, name, pin, op, path, nil, dst)
}
func trialHelperInput(ctx context.Context, name, pin, op, path string, input io.Reader, dst any) error {
	binary := filepath.Join("/Library/PrivilegedHelperTools", name)
	info, err := os.Lstat(binary)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0022 != 0 || info.Size() > 128<<20 {
		return errors.New("review helper missing or writable")
	}
	if st, ok := info.Sys().(*syscall.Stat_t); !ok || st.Uid != 0 {
		return errors.New("review helper owner changed")
	}
	raw, err := os.ReadFile(binary)
	if err != nil || contracts.SHA256(raw) != pin {
		return errors.New("review helper identity changed")
	}
	args := []string{op}
	if path != "" {
		args = append(args, path)
	}
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Stdin = input
	cmd.Dir = reviewHome
	cmd.Env = []string{"HOME=" + os.Getenv("HOME"), "PATH=/usr/bin:/bin", "GH_PROMPT_DISABLED=1"}
	cmd.WaitDelay = time.Second
	var out bytes.Buffer
	cmd.Stdout = &out
	if cmd.Run() != nil || jsoninput.Decode(bytes.TrimSpace(out.Bytes()), dst) != nil {
		return fmt.Errorf("%s held", op)
	}
	return nil
}

// RunUnattendedTrial consumes an owner-enrolled issue only once. An uncertain
// external effect is never replayed by relaunching the controller.
func RunUnattendedTrial(parent context.Context, output io.Writer) error {
	return unattended(parent, output, false)
}

// CheckUnattendedTrial exercises the same preflight without reserving a run.
func CheckUnattendedTrial(parent context.Context, output io.Writer) error {
	return unattended(parent, output, true)
}

// trialRevisionGuard binds all stages to the settings admitted for this run.
// Any replacement, including a broader policy or restoration, needs new admission.
func trialRevisionGuard(directory, admitted string) func(context.Context) error {
	return func(ctx context.Context) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		snapshot, e := providerconfig.Load(directory)
		if e != nil || snapshot.Revision != admitted {
			return providerconfig.ErrConflict
		}
		return nil
	}
}

func unattended(parent context.Context, output io.Writer, checkOnly bool) (runErr error) {
	if os.Geteuid() == 0 {
		return errors.New("use the enrolled service account")
	}
	var c trialController
	if jsoninput.Load(filepath.Join(reviewHome, "controller.json"), &c) != nil || !contracts.IsDigest(c.Revision) || !contracts.IsDigest(c.ObserverHash) || !contracts.IsDigest(c.ServiceHash) {
		return errors.New("trial controller is not enrolled")
	}
	return runEnrolledTrial(parent, output, checkOnly, reviewHome, c)
}

func runEnrolledTrial(parent context.Context, output io.Writer, checkOnly bool, home string, c trialController) (runErr error) {
	preAdmission := !checkOnly
	defer func() {
		if preAdmission && runErr != nil {
			runErr = errors.Join(runErr, recordStartupHold(home, c, output, runErr))
		}
	}()
	s, err := providerconfig.Load(home)
	if err != nil || s.Revision != c.Revision {
		return providerconfig.ErrConflict
	}
	p, err := s.ReleasePolicy(c.Scope)
	if err != nil || p.GitHub == nil || p.Reviews == nil || p.Delegation == nil || p.Delegation.Trial == nil || p.Delegation.Merge != "automatic" || p.Delegation.Review != "automatic" {
		return providerconfig.ErrDenied
	}
	d := p.Delegation
	g := d.Trial
	if g.Repair != nil {
		return providerconfig.ErrDenied
	} // The documentation trial cannot consume a repair issue.
	dir := filepath.Join(home, fmt.Sprintf("trial-%d-%d", p.GitHub.ID, g.Issue))
	if _, e := os.Lstat(dir); !errors.Is(e, os.ErrNotExist) {
		preAdmission = false
		return errors.New("trial already started or unavailable")
	}
	if !g.SigningReady(p.Reviews.Code.AppID) || c.Publisher.AppID != g.Publisher.AppID || c.Publisher.PublicSHA256 != g.Signing.PublisherKey {
		return providerconfig.ErrDenied
	}
	guard := trialRevisionGuard(home, s.Revision)
	if g.Journey != nil {
		if !c.RunControls {
			return providerconfig.ErrDenied
		}
		if _, err := s.TrialProbePolicy(providerconfig.TrialProbe{Scope: c.Scope, Revision: s.Revision}, time.Now()); err != nil {
			return err
		}
		original := guard
		guard = func(ctx context.Context) error {
			if !g.Journey.Active(time.Now()) {
				return providerconfig.ErrDenied
			}
			return original(ctx)
		}
	}
	var binding operator.NoticeBinding
	if c.RunControls {
		binding, err = trialBinding(home, c)
		if g.Journey != nil && binding.OperatorUID != g.Journey.Operator {
			return providerconfig.ErrDenied
		}
		if err != nil {
			return err
		}
		original := guard
		guard = func(ctx context.Context) error {
			current, e := trialBinding(home, c)
			if e != nil || current != binding {
				return errRunHold
			}
			return original(ctx)
		}
	}
	ctx, cancel := context.WithTimeout(parent, 45*time.Minute)
	defer cancel()
	ctx, cleanup, err := g.OpenReader(ctx, *p.GitHub, c.CLI, c.CLIHash)
	if err != nil {
		return err
	}
	defer func() { runErr = errors.Join(runErr, cleanup()) }()
	pub := github.TrialPublisher{Target: github.DelegatedTarget{Journey: g.Journey, Repository: *p.GitHub, Branch: p.Branch, Strategy: p.Strategy, Directory: d.Directory, Submitter: d.Submitter, Issue: g.Issue, Criteria: g.Criteria, PublisherBotID: d.PublisherBotID, Profiles: *p.Reviews, Pull: contracts.ReviewPullIdentity{Scope: c.Scope, Base: g.Base}}, Installation: g.Publisher, JWT: c.Publisher.Reader, Guard: guard}
	if err := c.checkTrialIdentities(ctx, d, p.Reviews.Code.AppID); err != nil {
		return err
	}
	if err := guard(ctx); err != nil {
		return err
	}
	if err = pub.CheckAdmission(ctx); err != nil {
		return err
	}
	if checkOnly {
		if err = cleanup(); err != nil {
			return err
		}
		return json.NewEncoder(output).Encode(map[string]any{"stage": "preflight", "issue": g.Issue, "revision": s.Revision})
	}
	if err = guard(ctx); err != nil {
		return err
	}
	journal, err := startTrialJournal(dir, pub.WriteScope(), output)
	if err != nil {
		// Once the directory exists, even an incomplete journal consumes
		// the issue. Never present a second pre-admission hold.
		_, statErr := os.Lstat(dir)
		preAdmission = errors.Is(statErr, os.ErrNotExist)
		return err
	}
	preAdmission = false
	path, record := journal.path, journal.record
	pub.Reserve = journal.reserveWrite
	var a providerconfig.SignedAcceptance
	var request providerconfig.AcceptanceRequest
	admission := trialAdmission{Issue: g.Issue, Base: g.Base, Revision: s.Revision, At: time.Now().UTC()}
	if err = record("admitted", admission); err != nil {
		return err
	}
	if c.RunControls {
		lease, e := indexTrial(home, binding, p.GitHub.ID, admission)
		if e != nil {
			return e
		}
		defer lease.Close()
	}
	var controls runControls
	var refs contracts.TrialReferences
	var stopControl func() error
	defer func() {
		if stopControl != nil {
			runErr = errors.Join(runErr, stopControl())
		}
		if controls.root != nil {
			controls.root.Close()
		}
	}()
	stages := trialStages{guard: guard, record: record,
		open: func(ctx context.Context) (contracts.ReviewPullIdentity, error) {
			if g.Journey != nil {
				content, e := journal.journeyWorker(ctx, *g.Journey, g.Base, guard, pub.CheckAdmission)
				if e != nil {
					return contracts.ReviewPullIdentity{}, e
				}
				pub.JourneyContent = content
			}
			result, err := pub.OpenTrial(ctx)
			if err == nil && result.Reconciled {
				err = record("pull-reconciled", result.Pull)
			}
			if err != nil {
				return contracts.ReviewPullIdentity{}, err
			}
			return result.Pull, nil
		},
		observe: func(ctx context.Context, id contracts.ReviewPullIdentity) error {
			pub.Target.Pull = id
			request = providerconfig.AcceptanceRequest{Revision: s.Revision, Pull: id, Issue: g.Issue, Criteria: g.Criteria}
			if err := record("target", request); err != nil {
				return err
			}
			if err := trialHelper(ctx, "factory-acceptance", c.ObserverHash, "evaluate", path("target"), &a); err != nil {
				return err
			}
			if _, e := s.CheckAcceptance(a); e != nil || a.Observation.Pull != id {
				return providerconfig.ErrDenied
			}
			if g.Journey != nil {
				expected, e := github.JourneyReport(id, pub.JourneyContent)
				if e != nil || a.Observation.Report != expected {
					return providerconfig.ErrDenied
				}
			}
			return record("acceptance", a)
		},
		ready: func(ctx context.Context) (string, error) {
			var failed *github.TrialCheckHold
			if g.RequestReviews {
				if err := pub.RequestTrialReviews(ctx); err != nil {
					return "", err
				}
				if err := record("requests_checked", pub.Target.Pull); err != nil {
					return "", err
				}
			}
			for {
				if e := guard(ctx); e != nil {
					return "", e
				}
				if c.RunControls {
					proof, observed, e := github.ObserveTrialReferences(ctx, pub.Target)
					if e == nil {
						refs = observed
						return proof, nil
					}
					failed = nil
					errors.As(e, &failed)
				} else if proof, e := github.ObserveDelegatedReview(ctx, pub.Target); e == nil {
					return proof, nil
				}
				select {
				case <-ctx.Done():
					if failed != nil {
						err := record("ci-hold", trialFailedChecks{Pull: request.Pull, Observation: failed.Observation})
						return "", errors.Join(ctx.Err(), err)
					}
					return "", ctx.Err()
				case <-time.After(time.Minute):
				}
			}
		},
		decide: func(ctx context.Context, proof string) (string, error) {
			var decision providerconfig.ServiceDecision
			if e := trialHelper(ctx, "factory-review-service", c.ServiceHash, "decide", path("acceptance"), &decision); e != nil {
				return "", e
			}
			if !decision.ValidFor(s, a, proof) {
				return "", providerconfig.ErrDenied
			}
			if err := record("signed", decision); err != nil {
				return "", err
			}
			pub.Evidence = proof
			digest, e := contracts.Digest(decision.Statement)
			if e != nil || !c.RunControls {
				return digest, e
			}
			deadline, ok := ctx.Deadline()
			grant, e := contracts.Digest(*g)
			if !ok || e != nil || guard(ctx) != nil {
				return "", errRunHold
			}
			if !refs.Valid() || refs.Repository != *p.GitHub || refs.Application != p.Reviews.Code.AppID {
				return "", errRunHold
			}
			target := runTarget{References: refs, Pull: request.Pull, Installation: binding.Installation, Run: digest, Policy: decision.Statement.Grant, Grant: grant, Evidence: proof, Operator: binding.OperatorUID, Expires: deadline.UTC()}
			controls.root, e = privateInstallRoot(dir)
			if e != nil || initializeRunRecord(controls.root, target) != nil {
				return "", errRunHold
			}
			controls.target = target
			controls.revalidate = func(ctx context.Context, t runTarget) error {
				if t != target || !decision.ValidFor(s, a, proof) {
					return errRunHold
				}
				return guard(ctx)
			}
			ep, e := operator.OpenNoticeEndpoint()
			if e != nil || ep.Binding() != binding {
				return "", errRunHold
			}
			stopControl, e = ep.StartRunControl(ctx, func(requestCtx context.Context, uid uint32, q operator.RunCommand) (operator.RunView, error) {
				if checkNoticeController(home, binding) != nil {
					return operator.RunView{}, errRunHold
				}
				return controls.handleCommand(requestCtx, uid, q)
			}, cancel)
			if e != nil {
				return "", errRunHold
			}
			return digest, nil
		},
		publish: func(ctx context.Context, role string) error {
			if e := journal.beforeCheck(ctx, role, pub.Evidence, guard); e != nil {
				return e
			}
			var result github.ReviewCheckPublication
			if e := trialHelper(ctx, "factory-review-service", c.ServiceHash, role, path("acceptance"), &result); e != nil {
				return e
			}
			if result.Role != role || result.State != "observed" || result.Check == nil || result.App != nil && result.App.RevocationStatus != "revoked" {
				return errors.New("check not confirmed")
			}
			return record(role+"-receipt", result.Check)
		},
		gate: func(ctx context.Context, digest string) error {
			var result struct {
				State  string                       `json:"state"`
				Pull   contracts.ReviewPullIdentity `json:"pull"`
				Digest string                       `json:"service_statement_sha256"`
			}
			if e := trialHelper(ctx, "factory-review-service", c.ServiceHash, "gate", path("acceptance"), &result); e != nil {
				return e
			}
			if result.State != "seven_checks_verified" || result.Pull != request.Pull || result.Digest != digest {
				return providerconfig.ErrDenied
			}
			return nil
		},
		merge: func(ctx context.Context, digest string) (string, error) {
			result, err := pub.MergeTrial(ctx, digest)
			if err != nil {
				return "", err
			}
			if result.Reconciled {
				if err := record("merge-reconciled", result.Revision); err != nil {
					return "", err
				}
			}
			return result.Revision, nil
		},
	}
	if c.RunControls {
		stages.controlPublication(&controls, func(ctx context.Context) error {
			current, e := github.ObserveDelegatedReview(ctx, pub.Target)
			if e != nil || current != pub.Evidence {
				return errRunHold
			}
			return nil
		})
	}
	if err = stages.run(ctx); err != nil {
		_ = record("held", map[string]any{"at": time.Now().UTC(), "state": "reconciliation_required"})
		return err
	}
	return nil
}

func (c trialController) checkTrialIdentities(ctx context.Context, d *providerconfig.ReviewDelegation, reviewID uint64) error {
	// Do not create a public ref when a required observer is unavailable.
	for _, helper := range []struct{ name, pin, key string }{
		{"factory-acceptance", c.ObserverHash, d.Observer.PublicKey},
		{"factory-review-service", c.ServiceHash, d.Service.PublicKey},
	} {
		var status struct {
			Public string `json:"public_key"`
		}
		if err := trialHelper(ctx, helper.name, helper.pin, "status", "", &status); err != nil || status.Public != helper.key {
			return errors.New("trial identity unavailable before admission")
		}
	}

	q := providerconfig.TrialProbe{Scope: c.Scope, Revision: c.Revision}
	raw, err := json.Marshal(q)
	if err != nil {
		return err
	}
	return checkTrialSigners(q, *d.Trial, reviewID, c.Publisher, c.Publisher.Check, func(status *trialSignerStatus) error {
		if err := trialHelperInput(ctx, "factory-review-service", c.ServiceHash, "trial-preflight", "", bytes.NewReader(raw), status); err != nil {
			return err
		}
		return ctx.Err()
	})
}

type trialSignerStatus struct {
	Verified providerconfig.TrialProbe    `json:"verified"`
	App      github.AppInstallationTarget `json:"app"`
	Pin      appsign.Pin                  `json:"pin"`
}

// Run both noninteractive signing checks before creating the one-use journal.
// Each identity is probed in its own binary. No JWT or signature crosses IPC.
func checkTrialSigners(q providerconfig.TrialProbe, g providerconfig.TrialGrant69, reviewID uint64, publisher appsign.Pin, probe func(uint64) error, review func(*trialSignerStatus) error) error {
	if q.Scope.Validate() != nil || !contracts.IsDigest(q.Revision) || !g.SigningReady(reviewID) || publisher.AppID != g.Publisher.AppID || publisher.PublicSHA256 != g.Signing.PublisherKey {
		return providerconfig.ErrDenied
	}
	if probe(g.Publisher.AppID) != nil {
		return errors.New("publisher App signing unavailable before admission")
	}
	var result trialSignerStatus
	if review(&result) != nil || result.Verified != q || result.App != g.Signing.Reviewer || result.Pin.AppID != reviewID || result.Pin.PublicSHA256 != g.Signing.ReviewerKey {
		return errors.New("review App signing or installation unavailable before admission")
	}
	return nil
}

// The directory is a single-use claim, including after an abrupt exit
// before the first receipt or before a hold could be recorded.
type trialJournal struct {
	dir    string
	scope  github.TrialWriteScope
	output io.Writer
}

func startTrialJournal(dir string, scope github.TrialWriteScope, output io.Writer) (trialJournal, error) {
	if err := os.Mkdir(dir, 0700); err != nil {
		return trialJournal{}, errors.New("existing trial or unavailable journal, reconcile before proceeding")
	}
	// Make the claim durable before any external write, even if the
	// process stops before the first journal entry.
	if err := syncDirectory(filepath.Dir(dir)); err != nil {
		return trialJournal{}, err
	}
	return trialJournal{dir, scope, output}, nil
}

func (j trialJournal) path(key string) string { return filepath.Join(j.dir, key+".json") }

func (j trialJournal) reserveWrite(intent github.TrialWriteIntent) error {
	if intent.TrialWriteScope != j.scope {
		return errors.New("trial write scope differs from journal")
	}
	switch intent.Operation {
	case "branch", "commit", "pull", "request-code", "request-security", "merge":
		return j.record("intent-"+intent.Operation, intent)
	default:
		return errors.New("unsupported trial operation")
	}
}

// Record local dispatch intent, then recheck authority after the disk write.
func (j trialJournal) beforeCheck(ctx context.Context, role, evidence string, guard func(context.Context) error) error {
	if (role != "code" && role != "security" && role != "policy") || !contracts.IsDigest(evidence) {
		return errors.New("invalid check dispatch")
	}
	if err := j.record("dispatch-"+role, trialReviewTiming{At: time.Now().UTC(), Evidence: evidence}); err != nil {
		return err
	}
	return guard(ctx)
}

func (j trialJournal) record(key string, value any) error {
	f, e := os.OpenFile(j.path(key), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	enc := json.NewEncoder(f).Encode(value)
	if err := errors.Join(enc, f.Sync(), f.Close()); err != nil {
		return err
	}
	folder, err := os.Open(j.dir)
	if err != nil {
		return err
	}
	defer folder.Close()
	if err = folder.Sync(); err != nil {
		return err
	}
	return json.NewEncoder(j.output).Encode(map[string]any{"stage": key, "at": time.Now().UTC(), "issue": j.scope.Issue})
}
