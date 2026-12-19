package contracts

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestManifestValidation(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	for _, rev := range []string{strings.Repeat("a", 40), strings.Repeat("b", 64), "opaque-revision-test"} {
		t.Run(rev, func(t *testing.T) {
			e, m := validRequest(now, rev)
			if err := m.Validate(e, now); err != nil {
				t.Fatalf("valid opaque revision rejected: %v", err)
			}
		})
	}
	cases := []struct {
		name   string
		mutate func(*Enrollment, *Manifest)
		code   string
	}{
		{"schema version", func(_ *Enrollment, m *Manifest) { m.SchemaVersion++ }, CodeInvalid},
		{"scope mismatch", func(_ *Enrollment, m *Manifest) { m.Scope.RepositoryID = "repo-b" }, CodeConflict},
		{"queue mismatch", func(e *Enrollment, _ *Manifest) { e.TaskQueue = ExpectedTaskQueue("/other/evidence") }, CodeConflict},
		{"base mismatch", func(_ *Enrollment, m *Manifest) { m.BaseRevision = "other" }, CodeConflict},
		{"epoch mismatch", func(_ *Enrollment, m *Manifest) { m.EpochID = "other" }, CodeConflict},
		{"expired at boundary", func(e *Enrollment, _ *Manifest) { e.ExpiresAt = now }, CodeExpired},
		{"too long epoch", func(e *Enrollment, _ *Manifest) { e.ExpiresAt = e.IssuedAt.Add(MaxEpoch + time.Second) }, CodeInvalid},
		{"future issuance", func(_ *Enrollment, m *Manifest) { m.IssuedAt = now.Add(time.Second) }, CodeInvalid},
		{"old issuance", func(e *Enrollment, m *Manifest) { m.IssuedAt = e.IssuedAt.Add(-time.Second) }, CodeInvalid},
		{"invalid identifier", func(_ *Enrollment, m *Manifest) { m.TaskID = "repo/a" }, CodeInvalid},
		{"message too large", func(_ *Enrollment, m *Manifest) { m.Message = strings.Repeat("x", MaxMessage+1) }, CodeInvalid},
		{"delay too long", func(_ *Enrollment, m *Manifest) { m.DelaySeconds = MaxDelay + 1 }, CodeInvalid},
		{"source credentials", func(_ *Enrollment, m *Manifest) { m.SourceURI = "https://user:password@example.com/task" }, CodeInvalid},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e, m := validRequest(now, "revision")
			tc.mutate(&e, &m)
			var rejection *Error
			if err := m.Validate(e, now); !errors.As(err, &rejection) || rejection.Code != tc.code {
				t.Fatalf("got %v, want %s", err, tc.code)
			}
		})
	}
}

func TestWorkflowIdentitySeparatesScopeFromPayload(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	e, m := validRequest(now, "revision")
	initialID := m.WorkflowID()
	initialDigest := requestDigest(t, m)

	changedPayload := m
	changedPayload.Message = "Different requested work"
	changedPayload.IssuedAt = m.IssuedAt.Add(-time.Second)
	if changedPayload.WorkflowID() != initialID || requestDigest(t, changedPayload) == initialDigest {
		t.Fatal("different input to the same submission must be detectable as a conflict")
	}

	otherRepo := m
	otherRepo.Scope.RepositoryID = "repo-b"
	otherEnrollment := e
	otherEnrollment.Scope = otherRepo.Scope
	if otherRepo.WorkflowID() == initialID || otherEnrollment.WorkflowID() == e.WorkflowID() {
		t.Fatal("repository collision would share admission or workflow history")
	}

	otherProject := m
	otherProject.Scope.ProjectID = "project-b"
	if otherProject.WorkflowID() == initialID {
		t.Fatal("project collision would share workflow history")
	}
}

func validRequest(now time.Time, rev string) (Enrollment, Manifest) {
	e := Enrollment{
		SchemaVersion: Version,
		Scope:         Scope{ProjectID: "project-a", RepositoryID: "repo-a", SourceID: "native"},
		EpochID:       "epoch-1", IssuedAt: now.Add(-time.Hour), ExpiresAt: now.Add(time.Hour),
		RepositoryPath: "/fixtures/repo-a", BaseRevision: rev, TemporalAddress: "127.0.0.1:7233",
		Namespace: "default", TaskQueue: ExpectedTaskQueue("/fixtures/evidence"), EvidenceRoot: "/fixtures/evidence",
	}
	return e, Manifest{
		SchemaVersion: Version, Scope: e.Scope, EpochID: e.EpochID,
		TaskID: "task-1", SubmissionID: "submission-1", IssuedAt: now, BaseRevision: rev,
		Message: "Fixture work", SourceURI: "https://example.com/tasks/1",
	}
}

func requestDigest(t *testing.T, m Manifest) string {
	t.Helper()
	digest, err := Digest(m)
	if err != nil {
		t.Fatal(err)
	}
	return digest
}

func TestManagedQueuesCannotBeSwappedAcrossSameEvidenceRoot(t *testing.T) {
	a, _ := validRequest(time.Now().UTC(), "revision-a")
	b := a
	b.Scope.RepositoryID = "repo-b"
	legacy := a.TaskQueue
	target := WorkerTarget{RunnerID: "runner-a", BootID: "boot-a", JournalID: SHA256([]byte("private journal"))}
	a.Worker, b.Worker = &target, &target
	a.TaskQueue = ExpectedWorkerTaskQueue(a.EvidenceRoot, a.Scope, target)
	b.TaskQueue = ExpectedWorkerTaskQueue(b.EvidenceRoot, b.Scope, target)
	if a.TaskQueue == b.TaskQueue || a.TaskQueue == legacy || b.TaskQueue == legacy {
		t.Fatal("managed queues collide with a sibling or the legacy queue")
	}
	for _, enrolled := range []Enrollment{a, b} {
		if err := enrolled.Validate(enrolled.IssuedAt); err != nil {
			t.Fatal(err)
		}
	}
	b.TaskQueue = a.TaskQueue
	if err := b.Validate(b.IssuedAt); err == nil {
		t.Fatal("sibling accepted a swapped queue")
	}
	a.TaskQueue = legacy
	if err := a.Validate(a.IssuedAt); err == nil {
		t.Fatal("managed enrollment accepted the legacy queue")
	}
}

func TestSingleRunEpochBoundaries(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(24 * time.Hour)
	for _, instant := range []time.Time{start.Add(-1), start, end.Add(-1), end, end.Add(1)} {
		err := ValidateEpoch("issue-40", start, end, instant)
		if (err == nil) != (!instant.Before(start) && instant.Before(end)) {
			t.Fatalf("unexpected epoch decision at %v: %v", instant, err)
		}
	}
	if ValidateEpoch("issue-40", start, end.Add(1), start) == nil ||
		ValidateEpoch("issue-40", start, start, start) == nil ||
		ValidateEpoch("issue-40", start.In(time.FixedZone("other", 3600)), end, start) == nil {
		t.Fatal("accepted invalid epoch")
	}
}
