package github

import (
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestJourneyReaderIsolation(t *testing.T) {
	b := readerFixture()
	b.Repository = contracts.PublicGitHubRepository{ID: 1493571361, Owner: "joel-n6", Name: "NW-Agentic-Software-Factory"}
	b.Issue = 156
	root := "/repos/" + b.Repository.Owner + "/" + b.Repository.Name
	for _, enabled := range []bool{false, true} {
		b.Journey = enabled
		for path, workflow := range map[string]bool{
			"/contents/" + contracts.JourneyFile + "?ref=" + baseSHA:                     true,
			"/contents/" + TrialFile + "?ref=" + baseSHA:                                 false,
			"/branches/" + url.PathEscape(contracts.JourneyBase):                         true,
			"/branches/" + url.PathEscape(TrialBase):                                     false,
			"/rules/branches/" + url.PathEscape(contracts.JourneyBase) + "?per_page=100": true,
		} {
			if b.allows(root+path) != (workflow == enabled) {
				t.Fatal(path, enabled)
			}
		}
		if b.allows(root+"/contents/other?ref="+baseSHA) || b.allows(root+"/branches/main") {
			t.Fatal("scope leaked")
		}
	}
	b.Issue++
	if b.valid() || b.allows(root+"/branches/"+url.PathEscape(contracts.JourneyBase)) {
		t.Fatal("wrong issue")
	}
}

func TestJourneyPublicationScope(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	g := &contracts.JourneyGrant{Issued: now, Expires: now.Add(time.Hour), Admission: contracts.SHA256([]byte("manifest")), Epoch: "test", Operator: 501}
	a := DelegatedTarget{Journey: g, Issue: 156, Repository: contracts.PublicGitHubRepository{ID: 1493571361, Owner: "joel-n6", Name: "NW-Agentic-Software-Factory"}, Criteria: contracts.JourneyCriteria, Submitter: contracts.GitHubReviewer{Login: "joel-n6", ID: 197001358}, Directory: "tests", Branch: contracts.JourneyBase, Strategy: "merge"}
	if !a.journeyReady() {
		t.Fatal("valid grant")
	}
	a.Repair = &AcceptedRepair{}
	if a.journeyReady() {
		t.Fatal("combined grant")
	}
	a.Repair = nil
	a.Branch = TrialBase
	if a.journeyReady() {
		t.Fatal("documentation branch")
	}
	a.Branch = contracts.JourneyBase
	g.Expires = now
	if a.journeyReady() {
		t.Fatal("expired")
	}
	f := delegatedFile{Name: contracts.JourneyFile, Status: "modified", Changes: 3, Patch: "fixture"}
	if !journeyFiles("tests", 1, []delegatedFile{f}) || journeyFiles("tests", 2, []delegatedFile{f, f}) || delegatedFiles("tests", 1, []delegatedFile{f}) {
		t.Fatal("file scope")
	}
	// This unrelated empty input checks syntax only. It cannot pass mutation replay.
	probe := "        verify(cases, events)\n        self.assertRaises(ValueError, verify, [], events)\n"
	if !journeyAssertions(probe) {
		t.Fatal("valid shape")
	}
	for _, bad := range []string{"", probe + "        import sys\n", strings.Replace(probe, "[]", "other", 1), strings.Replace(probe, "ValueError", "Exception", 1), strings.TrimSuffix(probe, "\n")} {
		if journeyAssertions(bad) {
			t.Fatal("unsupported shape")
		}
	}
}
