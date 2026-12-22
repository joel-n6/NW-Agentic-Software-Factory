package contracts

import "testing"

func TestAttemptSpendRequiresExactOperatorRow(t *testing.T) {
	scope := Scope{ProjectID: "example", RepositoryID: "repo", SourceID: "local"}
	run := RunRef{WorkflowID: "task", RunID: "one"}
	for _, ref := range []LaunchRef{
		{Scope: scope, Run: run, StepID: "builder", AttemptID: "one", LaunchID: "public-file"},
		{Scope: scope, Run: run, StepID: "builder-repair", AttemptID: "two", LaunchID: "clamp"},
	} {
		attempt := 1
		if ref.AttemptID == "two" {
			attempt = 2
		}
		pin, _ := Digest(ref)
		row := OperatorWork{Run: run, BuildAttempt: attempt, DeliveryStage: DeliveryVerify, BuilderLaunchSHA256: pin,
			Spend: &AttemptSpend{LaunchSHA256: pin, ObservedAt: "2026-12-01T00:00:00Z", Ceiling: 15, Reserved: 15, Remaining: 0}}
		if !row.validSpend(scope) {
			t.Fatal("rejected valid observation")
		}
		other := scope
		other.RepositoryID = "other"
		if row.validSpend(other) {
			t.Fatal("different repository")
		}
		changed := row
		changed.Run.RunID = "different"
		if changed.validSpend(scope) {
			t.Fatal("different run")
		}
		changed = row
		changed.BuildAttempt = 3 - attempt
		if changed.validSpend(scope) {
			t.Fatal("different attempt")
		}
		row.Spend.LaunchSHA256 = SHA256([]byte("other"))
		if row.validSpend(scope) {
			t.Fatal("different reservation")
		}
	}
}
