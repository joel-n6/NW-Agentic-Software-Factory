package contracts

import "testing"

func TestRepositoryPinsMatchByIDAndCaseInsensitiveName(t *testing.T) {
	saved := PublicGitHubRepository{Owner: "fixture", Name: "release", ID: 100}
	for _, check := range []struct {
		name  string
		other PublicGitHubRepository
		same  bool
	}{
		{"identical", saved, true},
		{"letter case only", PublicGitHubRepository{Owner: "Fixture", Name: "RELEASE", ID: 100}, true},
		{"different ID", PublicGitHubRepository{Owner: "fixture", Name: "release", ID: 101}, false},
		{"different owner", PublicGitHubRepository{Owner: "fixtures", Name: "release", ID: 100}, false},
		{"different name", PublicGitHubRepository{Owner: "fixture", Name: "releases", ID: 100}, false},
	} {
		if got := saved.Same(check.other); got != check.same {
			t.Errorf("%s: Same = %t, want %t", check.name, got, check.same)
		}
	}
}
