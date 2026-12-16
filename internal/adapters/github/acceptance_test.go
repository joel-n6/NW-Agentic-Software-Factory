package github

import "testing"

func TestTrialAcceptsOnlyRequestedParagraph(t *testing.T) {
	task, err := taskFromIssue(`{"file":"docs/trials/unattended.md","append_paragraph":"All seven required checks must pass on the same commit before a protected merge."}`, "docs/trials")
	if err != nil || task.File != TrialFile {
		t.Fatal(err)
	}
	for _, bad := range []string{"../other.md", "docs/other.md", "docs/trials/../other.md", "docs/trials/b.sh"} {
		if _, err = taskFromIssue(`{"file":"`+bad+`","append_paragraph":"A sentence here."}`, "docs/trials"); err == nil {
			t.Fatal(bad)
		}
	}
	before := "Prior.\n"
	after := before + "\n" + task.Paragraph + "\n"
	entry := trialEntry{Path: task.File, Mode: "100644", Type: "blob", SHA: "before"}
	base := map[string]trialEntry{task.File: entry, "other": {Path: "other", SHA: "original"}}
	entry.SHA = "after"
	head := map[string]trialEntry{task.File: entry, "other": base["other"]}
	if err = compareTrial(task, base, head, before, after); err != nil {
		t.Fatal(err)
	}
	for _, tampered := range []string{before, after + "extra\n", "edited" + after, after + task.Paragraph + "\n"} {
		if compareTrial(task, base, head, before, tampered) == nil {
			t.Fatal("extra change")
		}
	}
	head["other"] = trialEntry{Path: "other", SHA: "different"}
	if compareTrial(task, base, head, before, after) == nil {
		t.Fatal("extra file changed")
	}
	head["other"] = base["other"]
	entry.Mode = "120000"
	head[task.File] = entry
	if compareTrial(task, base, head, before, after) == nil {
		t.Fatal("mode changed")
	}
}
