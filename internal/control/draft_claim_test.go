package control

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
)

func TestDraftReservationPersistsAcrossConcurrentCallsAndRestart(t *testing.T) {
	installed, a, b := newDraftReservationFixture(t, false)
	first := contracts.SHA256([]byte("first approval"))
	another := contracts.SHA256([]byte("different approval"))
	const head = "factory-fixture/candidate"
	reserved, err := installed.DraftReserved(t.Context(), a, "test-namespace", 55, "main", head, first)
	if err != nil || reserved {
		t.Fatalf("unattempted target reported as reserved: %t, %v", reserved, err)
	}
	ready := make(chan struct{})
	result := make(chan error, 2)
	var contenders sync.WaitGroup
	for _, env := range []contracts.Enrollment{a, b} {
		contenders.Go(func() {
			<-ready
			result <- installed.ReserveDraft(t.Context(), env, "test-namespace", 55, "main", head, first)
		})
	}
	close(ready)
	contenders.Wait()
	close(result)
	successes := 0
	for err := range result {
		if err == nil {
			successes++
			continue
		}
		expectCode(t, err, contracts.CodeConflict)
	}
	if successes != 1 {
		t.Fatalf("got %d successful reservations, want one", successes)
	}

	reopened := &Installation{root: installed.root, ID: installed.ID}
	expectCode(t, reopened.ReserveDraft(t.Context(), a, "test-namespace", 55, "main", head, another), contracts.CodeConflict)
	expectCode(t, reopened.ReserveDraft(t.Context(), b, "test-namespace", 55, "main", head, another), contracts.CodeConflict)
	// A caller with the same reviewed publication and winning enrollment
	// can reconcile without posting again. Replacing either binding fails.
	reads := 0
	for _, enrollment := range []contracts.Enrollment{a, b} {
		exact, err := reopened.DraftReserved(t.Context(), enrollment, "test-namespace", 55, "main", head, first)
		if exact && err == nil {
			reads++
		} else {
			expectCode(t, err, contracts.CodeConflict)
		}
		_, err = reopened.DraftReserved(t.Context(), enrollment, "test-namespace", 55, "main", head, another)
		expectCode(t, err, contracts.CodeConflict)
	}
	if reads != 1 {
		t.Fatalf("found %d matching readbacks, want one", reads)
	}
	expectCode(t, reopened.ReserveDraft(t.Context(), a, "test-namespace", 55, "changed-base", head, another), contracts.CodeInvalid)
	expectCode(t, reopened.ReserveDraft(t.Context(), a, "different-namespace", 55, "main", "factory-fixture/unused", another), contracts.CodeConflict)

	stale := a
	stale.EpochID = "0123456789abcdef0123456789abcdef"
	expectCode(t, reopened.ReserveDraft(t.Context(), stale, "test-namespace", 55, "main", "factory-fixture/unused", another), contracts.CodeConflict)

	if err := reopened.ReserveDraft(t.Context(), a, "test-namespace", 56, "main", head, another); err != nil {
		t.Fatalf("distinct GitHub repository could not reserve its head: %v", err)
	}
	if err := reopened.ReserveDraft(t.Context(), a, "test-namespace", 55, "main", "factory-fixture/next", another); err != nil {
		t.Fatalf("distinct branch could not reserve its head: %v", err)
	}
}

func TestBranchReservationCompetesAcrossOwnersAndAllowsOneDraft(t *testing.T) {
	installed, a, b := newDraftReservationFixture(t, false)
	branchApproval := contracts.SHA256([]byte("branch approval"))
	draftApproval := contracts.SHA256([]byte("draft approval"))
	const head = "factory-fixture/candidate"
	ready := make(chan struct{})
	type attemptResult struct {
		owner contracts.Enrollment
		err   error
	}
	results := make(chan attemptResult, 2)
	var contenders sync.WaitGroup
	for _, enrollment := range []contracts.Enrollment{a, b} {
		contenders.Go(func() {
			<-ready
			err := installed.ReserveBranch(t.Context(), enrollment, "test-namespace", 55, "main", head, branchApproval)
			results <- attemptResult{owner: enrollment, err: err}
		})
	}
	close(ready)
	contenders.Wait()
	close(results)

	var winner, loser contracts.Enrollment
	for result := range results {
		if result.err == nil {
			if winner.EpochID != "" {
				t.Fatal("more than one branch publication was reserved for the same remote head")
			}
			winner = result.owner
		} else {
			expectCode(t, result.err, contracts.CodeConflict)
			loser = result.owner
		}
	}
	if winner.EpochID == "" || loser.EpochID == "" {
		t.Fatal("expected one winning and one blocked branch reservation")
	}

	reopened := &Installation{root: installed.root, ID: installed.ID}
	branchReserved, err := reopened.BranchReserved(t.Context(), winner, "test-namespace", 55, "main", head, branchApproval)
	if err != nil || !branchReserved {
		t.Fatalf("reopened installation lost the winning branch reservation: %t, %v", branchReserved, err)
	}
	_, err = reopened.BranchReserved(t.Context(), winner, "test-namespace", 55, "main", head, draftApproval)
	expectCode(t, err, contracts.CodeConflict)
	_, err = reopened.BranchReserved(t.Context(), loser, "test-namespace", 55, "main", head, branchApproval)
	expectCode(t, err, contracts.CodeConflict)
	expectCode(t, reopened.ReserveDraft(t.Context(), loser, "test-namespace", 55, "main", head, draftApproval), contracts.CodeConflict)
	draftReserved, err := reopened.DraftReserved(t.Context(), winner, "test-namespace", 55, "main", head, draftApproval)
	if err != nil || draftReserved {
		t.Fatalf("branch reservation consumed the independent draft approval: %t, %v", draftReserved, err)
	}
	if err := reopened.ReserveDraft(t.Context(), winner, "test-namespace", 55, "main", head, draftApproval); err != nil {
		t.Fatalf("the same enrollment could not reserve its draft: %v", err)
	}

	expectCode(t, reopened.ReserveBranch(t.Context(), winner, "test-namespace", 55, "main", head, branchApproval), contracts.CodeConflict)
	expectCode(t, reopened.ReserveDraft(t.Context(), winner, "test-namespace", 55, "main", head, draftApproval), contracts.CodeConflict)
	branchReserved, err = reopened.BranchReserved(t.Context(), winner, "test-namespace", 55, "main", head, branchApproval)
	if err != nil || !branchReserved {
		t.Fatalf("the later draft reset the branch readback: %t, %v", branchReserved, err)
	}
	draftReserved, err = reopened.DraftReserved(t.Context(), winner, "test-namespace", 55, "main", head, draftApproval)
	if err != nil || !draftReserved {
		t.Fatalf("draft reservation was not retained: %t, %v", draftReserved, err)
	}
}

func TestBranchPublicationUpgradeRetainsLegacyDraftReservation(t *testing.T) {
	installed, a, _ := newDraftReservationFixture(t, false)
	// This is the exact draft-only shape and strict decoder used by the previous
	// release. That release must refuse a journal with any branch records.
	type previousJournal struct {
		SchemaVersion  int                  `json:"schema_version"`
		InstallationID string               `json:"installation_id"`
		Attempts       []publicationAttempt `json:"attempts"`
	}
	var old previousJournal
	draftApproval := contracts.SHA256([]byte("prior draft approval"))
	branchApproval := contracts.SHA256([]byte("new branch approval"))
	const head = "factory-fixture/existing-draft"
	finalHead := "factory-fixture/new-branch"
	enrollment, err := contracts.Digest(a)
	if err != nil {
		t.Fatal(err)
	}
	legacy := previousJournal{SchemaVersion: 1, InstallationID: installed.ID, Attempts: []publicationAttempt{{
		RepositoryID: 55, BaseBranch: "main", HeadBranch: head,
		EnrollmentSHA256: enrollment, ApprovalSHA256: draftApproval,
	}}}
	path := filepath.Join(installed.root, draftJournalName)
	witness := filepath.Join(installed.root, draftWitnessName)
	data, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(witness, []byte(contracts.SHA256(data)), 0o600); err != nil {
		t.Fatal(err)
	}

	read := func() []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	reserved, err := installed.DraftReserved(t.Context(), a, "test-namespace", 55, "main", head, draftApproval)
	if err != nil || !reserved {
		t.Fatalf("new binary did not read exact legacy draft state: %t, %v", reserved, err)
	}
	expectCode(t, installed.ReserveBranch(t.Context(), a, "test-namespace", 55, "main", head, branchApproval), contracts.CodeConflict)
	if !bytes.Equal(read(), data) || jsoninput.Decode(read(), &old) != nil || old.SchemaVersion != 1 {
		t.Fatal("reading the legacy journal or rejecting a collision changed its wire format")
	}
	if err := installed.ReserveBranch(t.Context(), a, "test-namespace", 55, "main", finalHead, branchApproval); err != nil {
		t.Fatal(err)
	}
	if err := jsoninput.Decode(read(), &old); err == nil {
		t.Fatal("the previous release could read and rewrite a journal containing branch dispatch state")
	}
	if fresh, err := installed.own(t.Context(), a, "test-namespace", false); err != nil || fresh {
		t.Fatalf("ordinary repository ownership failed after journal upgrade: fresh=%t, err=%v", fresh, err)
	}
	reopened := &Installation{root: installed.root, ID: installed.ID}
	expectCode(t, reopened.ReserveDraft(t.Context(), a, "test-namespace", 55, "main", head, draftApproval), contracts.CodeConflict)
	expectCode(t, reopened.ReserveBranch(t.Context(), a, "test-namespace", 55, "main", finalHead, branchApproval), contracts.CodeConflict)
}

func TestDraftReservationPreservesOwnershipThroughPartialAndCompleteRecovery(t *testing.T) {
	installed, a, _ := newDraftReservationFixture(t, false)
	files := func(name string) string { return filepath.Join(installed.root, name) }
	read := func(name string) []byte {
		t.Helper()
		data, err := os.ReadFile(files(name))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	write := func(name string, value []byte) {
		t.Helper()
		if err := os.WriteFile(files(name), value, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	registryBefore, lockBefore := read(registryName), read(registryLock)
	journalBefore, witnessBefore := read(draftJournalName), read(draftWitnessName)
	approval := contracts.SHA256([]byte("approval"))
	branchApproval := contracts.SHA256([]byte("branch approval"))
	reserveBranch := func() error {
		return installed.ReserveBranch(t.Context(), a, "test-namespace", 55, "main", "factory-fixture/candidate", branchApproval)
	}
	if err := reserveBranch(); err != nil {
		t.Fatal(err)
	}
	reserve := func() error {
		return installed.ReserveDraft(t.Context(), a, "test-namespace", 55, "main", "factory-fixture/candidate", approval)
	}
	if err := reserve(); err != nil {
		t.Fatal(err)
	}
	journalAfter, witnessAfter := read(draftJournalName), read(draftWitnessName)
	checkOwner := func() {
		t.Helper()
		if !bytes.Equal(read(registryName), registryBefore) || !bytes.Equal(read(registryLock), lockBefore) {
			t.Fatal("draft reservation changed the original ownership registry or witness")
		}
		var previous struct {
			SchemaVersion  int               `json:"schema_version"`
			InstallationID string            `json:"installation_id"`
			Owners         []repositoryOwner `json:"owners"`
		}
		if err := jsoninput.Decode(read(registryName), &previous); err != nil {
			t.Fatalf("old strict JSON reader failed: %v", err)
		}
		if fresh, err := installed.own(t.Context(), a, "test-namespace", false); err != nil || fresh {
			t.Fatalf("ordinary work lost its installed owner: fresh=%t, err=%v", fresh, err)
		}
	}
	checkOwner()

	for _, tc := range []struct {
		name  string
		older []byte
		saved []byte
	}{
		{draftJournalName, journalBefore, journalAfter},
		{draftWitnessName, witnessBefore, witnessAfter},
	} {
		write(tc.name, tc.older)
		expectCode(t, reserve(), contracts.CodeMissingLineage)
		expectCode(t, reserveBranch(), contracts.CodeMissingLineage)
		checkOwner()
		write(tc.name, tc.saved)

		if err := os.Remove(files(tc.name)); err != nil {
			t.Fatal(err)
		}
		expectCode(t, reserve(), contracts.CodeMissingLineage)
		expectCode(t, reserveBranch(), contracts.CodeMissingLineage)
		if _, err := os.Stat(files(tc.name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("missing draft state was recreated: %v", err)
		}
		checkOwner()
		write(tc.name, tc.saved)
	}

	// Both original bytes were restored into new filesystem objects.
	reserved, err := installed.DraftReserved(t.Context(), a, "test-namespace", 55, "main", "factory-fixture/candidate", approval)
	if err != nil || !reserved {
		t.Fatalf("complete restore lost the reservation: %t, %v", reserved, err)
	}
	expectCode(t, reserve(), contracts.CodeConflict)
	expectCode(t, reserveBranch(), contracts.CodeConflict)
}

func TestExistingInstallWithoutDraftJournalCanWorkButCannotPublish(t *testing.T) {
	installed, a, _ := newDraftReservationFixture(t, true)
	if fresh, err := installed.own(t.Context(), a, "test-namespace", false); err != nil || fresh {
		t.Fatalf("prefeature installation cannot use its owner: fresh=%t, err=%v", fresh, err)
	}
	approval := contracts.SHA256([]byte("review"))
	_, err := installed.DraftReserved(t.Context(), a, "test-namespace", 55, "main", "factory-fixture/candidate", approval)
	expectCode(t, err, contracts.CodeMissingLineage)
	err = installed.ReserveDraft(t.Context(), a, "test-namespace", 55, "main", "factory-fixture/candidate", approval)
	expectCode(t, err, contracts.CodeMissingLineage)
	err = installed.ReserveBranch(t.Context(), a, "test-namespace", 55, "main", "factory-fixture/candidate", approval)
	expectCode(t, err, contracts.CodeMissingLineage)
	for _, name := range []string{draftJournalName, draftWitnessName} {
		if _, err := os.Stat(filepath.Join(installed.root, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("existing installation silently initialized %s: %v", name, err)
		}
	}
}

func newDraftReservationFixture(t *testing.T, prefeature bool) (*Installation, contracts.Enrollment, contracts.Enrollment) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatal(err)
	}
	i := &Installation{root: root, ID: contracts.SHA256([]byte("draft reservation installation"))}
	dir, err := privateInstallRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	lock, err := dir.OpenFile(registryLock, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(saveRegistry(dir, lock, ownershipRegistry{SchemaVersion: contracts.Version,
		InstallationID: i.ID, Owners: []repositoryOwner{}}), lock.Close()); err != nil {
		t.Fatal(err)
	}
	if !prefeature {
		if err := initializeDraftJournal(dir, i.ID); err != nil {
			t.Fatal(err)
		}
	}
	pair := testRepositories(t)
	owners := make([]contracts.Enrollment, len(pair.Repositories))
	for n, target := range pair.Repositories {
		e, err := LoadEnrollment(target.Enrollment)
		if err != nil {
			t.Fatal(err)
		}
		fresh, err := i.own(t.Context(), e, "test-namespace", true)
		if !fresh || err != nil {
			t.Fatalf("fixture owner was not registered: %t, %v", fresh, err)
		}
		owners[n] = e
	}
	return i, owners[0], owners[1]
}

func TestStagedBranchJournal(t *testing.T) {
	i, a, b := newDraftReservationFixture(t, false)
	const head = "factory-fixture/staged"
	pin := contracts.SHA256([]byte("original approval"))
	check := func(e contracts.Enrollment, digest string) error {
		return i.CheckStagedBranch(t.Context(), e, "test-namespace", 55, head, digest)
	}
	if err := check(a, ""); err != nil {
		t.Fatal(err)
	}
	expectCode(t, check(a, pin), contracts.CodeConflict)
	if err := i.ReserveBranch(t.Context(), a, "test-namespace", 55, "main", head, pin); err != nil {
		t.Fatal(err)
	}
	expectCode(t, check(a, ""), contracts.CodeConflict)
	expectCode(t, check(b, pin), contracts.CodeConflict)
	expectCode(t, check(a, contracts.SHA256([]byte("other"))), contracts.CodeConflict)
	if err := check(a, pin); err != nil {
		t.Fatal(err)
	}
	if err := i.ReserveDraft(t.Context(), a, "test-namespace", 55, "main", head, contracts.SHA256([]byte("draft"))); err != nil {
		t.Fatal(err)
	}
	expectCode(t, check(a, pin), contracts.CodeConflict)
}
