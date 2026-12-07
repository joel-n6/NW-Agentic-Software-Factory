package control

import (
	"errors"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/lima"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestClampDeliveryBindsExactReviewedSource(t *testing.T) {
	issued := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	source := contracts.Enrollment{
		SchemaVersion: contracts.Version, Scope: contracts.Scope{ProjectID: "test-project", RepositoryID: "renamed", SourceID: "test-source"},
		EpochID: "first", IssuedAt: issued, ExpiresAt: issued.Add(time.Hour), RepositoryPath: "/fixture/a",
		BaseRevision: "supported-synthetic-base", Namespace: "default", TemporalAddress: "127.0.0.1:7233", EvidenceRoot: "/fixture/evidence",
	}
	source.TaskQueue = contracts.ExpectedTaskQueue(source.EvidenceRoot)
	cfg := ClampDeliveryConfig{SourceEnrollment: source}
	if err := cfg.checkSource(source); err != nil {
		t.Fatal(err)
	}
	bound := source
	bound.Delivery = &contracts.DeliveryTarget{ConfigSHA256: contracts.SHA256([]byte("reviewed config"))}
	bound.TaskQueue = contracts.ExpectedDeliveryTaskQueue(bound.EvidenceRoot, bound.Scope, *bound.Delivery)
	if err := cfg.checkSource(bound); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name   string
		change func(*contracts.Enrollment)
	}{
		{"same-name foreign checkout", func(e *contracts.Enrollment) { e.RepositoryPath = "/fixture/b" }},
		{"same checkout different project", func(e *contracts.Enrollment) { e.Scope.ProjectID = "foreign" }},
		{"base changed", func(e *contracts.Enrollment) { e.BaseRevision = "foreign-base" }},
		{"epoch changed", func(e *contracts.Enrollment) { e.EpochID = "foreign" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			foreign := source
			test.change(&foreign)
			var rejected *contracts.Error
			if err := cfg.checkSource(foreign); !errors.As(err, &rejected) || rejected.Code != contracts.CodeConflict {
				t.Fatalf("expected exact source conflict, got %v", err)
			}
		})
	}
}

func TestLegacyVerifierEnrollmentRefusesNewStageStarts(t *testing.T) {
	for _, stage := range []string{contracts.DeliveryBuild, contracts.DeliveryCommit, contracts.DeliveryVerify} {
		_, err := (ClampDelivery{RecoveryOnly: true}).Advance(t.Context(), contracts.DeliveryStep{
			Action: contracts.DeliveryStart, Call: contracts.DeliveryCall{Stage: stage},
		})
		var coded *contracts.Error
		if !errors.As(err, &coded) || coded.Code != contracts.CodeConflict {
			t.Fatalf("%s start was not rejected before any effect: %v", stage, err)
		}
	}
}

func TestPublicTaskSelectsOnlyItsIndependentlyReviewedWorkerPair(t *testing.T) {
	check := contracts.PythonCLICheck{SchemaVersion: contracts.Version, File: "minutes.py",
		Cases: []contracts.PythonCLICase{{Stdin: "1\n", ExpectedStdout: "1\n"}}}
	digest, err := check.Digest()
	if err != nil {
		t.Fatal(err)
	}
	task := contracts.PublicFileTask{SchemaVersion: contracts.Version, File: check.File,
		PreimageSHA256: contracts.SHA256([]byte("old file")), Instructions: "Round up.", CheckSHA256: digest}
	cfg := ClampDeliveryConfig{Task: &task, Native: lima.WorkerConfig{
		PublicTaskGateway: true, NativeProfileSHA256: lima.PublicTaskNativeProfileSHA256()},
		Verifier: lima.WorkerConfig{PythonCheck: &check}}
	expected, _ := contracts.Digest(task)
	target, err := cfg.taskTarget()
	if err != nil || target.TaskSHA256 != expected || target.File != task.File {
		t.Fatalf("approved task differs from its target: %+v (%v)", target, err)
	}
	for _, modify := range []func(*ClampDeliveryConfig){
		func(c *ClampDeliveryConfig) { c.Native.ReviewedGateway = true },
		func(c *ClampDeliveryConfig) { c.Task = nil },
		func(c *ClampDeliveryConfig) { c.Verifier.PythonCheck = nil },
		func(c *ClampDeliveryConfig) { wrong := *c.Task; wrong.File = "other.py"; c.Task = &wrong },
		func(c *ClampDeliveryConfig) {
			wrong := *c.Verifier.PythonCheck
			wrong.Cases = []contracts.PythonCLICase{{Stdin: "1\n", ExpectedStdout: "0\n"}}
			c.Verifier.PythonCheck = &wrong
		},
	} {
		wrong := cfg
		modify(&wrong)
		if _, err := wrong.taskTarget(); err == nil {
			t.Fatal("accepted a substituted task runner or independent check")
		}
	}
}

func TestFundedPublicTaskBindsSeparateDeliveryTarget(t *testing.T) {
	check := contracts.PythonCLICheck{SchemaVersion: contracts.Version, File: "conversion.py",
		Cases: []contracts.PythonCLICase{{Stdin: "1\n", ExpectedStdout: "2\n"}}}
	digest, err := check.Digest()
	if err != nil {
		t.Fatal(err)
	}
	cfg := ClampDeliveryConfig{
		Task: &contracts.PublicFileTask{SchemaVersion: contracts.Version, File: check.File,
			PreimageSHA256: contracts.SHA256([]byte("print(1)\n")), Instructions: "Double the given value.", CheckSHA256: digest},
		Native: lima.WorkerConfig{FundedPublicTaskGateway: true, PublicTaskModel: contracts.PublicTaskLunaModel,
			NativeProfileSHA256: lima.FundedPublicTaskNativeProfileSHA256()},
		Verifier: lima.WorkerConfig{PythonCheck: &check},
	}
	funded, err := cfg.taskTarget()
	if err != nil || !funded.FundedPublicTask || funded.File != check.File {
		t.Fatalf("could not bind funded task: %+v, %v", funded, err)
	}
	synthetic := cfg
	synthetic.Native.FundedPublicTaskGateway, synthetic.Native.PublicTaskGateway = false, true
	synthetic.Native.NativeProfileSHA256 = lima.PublicTaskNativeProfileFor(contracts.PublicTaskLunaModel)
	unfunded, err := synthetic.taskTarget()
	scope := contracts.Scope{ProjectID: "project", RepositoryID: "repo", SourceID: "source"}
	if err != nil || unfunded.FundedPublicTask || unfunded.TaskSHA256 != funded.TaskSHA256 ||
		contracts.ExpectedDeliveryTaskQueue("/evidence", scope, funded) == contracts.ExpectedDeliveryTaskQueue("/evidence", scope, unfunded) {
		t.Fatalf("synthetic and funded targets did not retain separate delivery queues: %+v, %v", unfunded, err)
	}
	cfg.Native.NativeProfileSHA256 = synthetic.Native.NativeProfileSHA256
	if _, err := cfg.taskTarget(); err == nil {
		t.Fatal("funded enrollment admitted the synthetic Luna profile")
	}
}
