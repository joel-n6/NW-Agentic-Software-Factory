package providerconfig

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"os"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestReleasePolicyChangesRequirePreviousEditor(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	editor := func(id string) (*contracts.LocalReviewAuthority, ed25519.PrivateKey) {
		public, private, err := ed25519.GenerateKey(nil)
		if err != nil {
			t.Fatal(err)
		}
		return &contracts.LocalReviewAuthority{Principal: id, PublicKey: base64.StdEncoding.EncodeToString(public)}, private
	}
	oldEditor, oldKey := editor("old-editor")
	newEditor, newKey := editor("new-editor")
	a := contracts.Scope{ProjectID: "fixture", RepositoryID: "a", SourceID: "native"}
	b := contracts.Scope{ProjectID: "fixture", RepositoryID: "b", SourceID: "native"}
	repo := contracts.PublicGitHubRepository{Owner: "fixture", Name: "release", ID: 10}
	config := Empty()
	config.Repositories = []Repository{
		{Scope: a, Allowed: []string{}, Release: &ReleasePolicy{Branch: "main", Strategy: "squash", GitHub: &repo, PolicyEditor: oldEditor}},
		{Scope: b, Allowed: []string{}, Release: &ReleasePolicy{Branch: "develop", Strategy: "merge"}},
	}
	saved, err := Save(t.Context(), dir, "", config)
	if err != nil {
		t.Fatal(err)
	}
	previous, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	*config.Repositories[0].Release = ReleasePolicy{Branch: "main", Strategy: "squash", GitHub: &repo, PolicyEditor: newEditor}
	changes, err := PreviewPolicyChanges(previous, config)
	if err != nil || len(changes) != 1 || changes[0].Principal != oldEditor.Principal {
		t.Fatalf("unexpected transfer preview: %+v %v", changes, err)
	}
	raw, err := base64.StdEncoding.DecodeString(changes[0].Message)
	if err != nil {
		t.Fatal(err)
	}
	sign := func(key ed25519.PrivateKey, scope contracts.Scope) []PolicyApproval {
		return []PolicyApproval{{Scope: scope, Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(key, raw))}}
	}
	for _, signatures := range [][]PolicyApproval{nil, sign(newKey, a), sign(oldKey, b)} {
		if _, err := SaveWithPolicyApprovals(t.Context(), dir, saved.Revision, config, signatures); !errors.Is(err, ErrDenied) {
			t.Fatalf("an unauthorized policy change was accepted: %v", err)
		}
	}
	rotated, err := SaveWithPolicyApprovals(t.Context(), dir, saved.Revision, config, sign(oldKey, a))
	if err != nil || rotated.Config.Repositories[0].Release.PolicyEditor.Principal != newEditor.Principal {
		t.Fatalf("previous policy editor could not rotate authority: %+v %v", rotated, err)
	}
	history, err := History(dir)
	if err != nil || history.Current != rotated.Revision || len(history.Entries) != 2 || history.Entries[0].Previous != saved.Revision {
		t.Fatalf("unexpected policy history: %+v %v", history, err)
	}
	audit := history.Entries[0].Repositories[0]
	if audit.Scope != a || audit.PreviousEditor != oldEditor.Principal || audit.PreviousPolicy != changes[0].Change.Previous || audit.Policy != changes[0].Change.Next || audit.ApprovalDigest != contracts.SHA256([]byte(sign(oldKey, a)[0].Signature)) {
		t.Fatalf("rotation evidence %+v", audit)
	}
	config.Repositories[0].Release = nil
	if _, err := SaveWithPolicyApprovals(t.Context(), dir, rotated.Revision, config, sign(oldKey, a)); !errors.Is(err, ErrDenied) {
		t.Fatalf("an old signature could remove a policy after rotation: %v", err)
	}
	reopened, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	config = reopened.Config
	// Re-use of the same public repository under a second scope would allow
	// the old scope's authorized policy to be routed around.
	config.Repositories[1].Release.GitHub = &repo
	if err := config.Validate(); !errors.Is(err, ErrInvalid) {
		t.Fatalf("another scope could claim the governed public release repository: %v", err)
	}
}
