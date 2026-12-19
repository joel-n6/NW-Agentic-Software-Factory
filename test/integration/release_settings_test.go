//go:build integration

package integration

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
)

// Exercise the console and CLI as independent clients of the same durable store.
func verifyReleaseSettingsRestart(t *testing.T, factory string) {
	work, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir, input := filepath.Join(work, "settings"), filepath.Join(work, "input.json")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	cli := func(action string, args ...string) []byte {
		return command(t, work, factory, append([]string{"settings", action, "--settings", dir}, args...)...)
	}
	keys := map[string]ed25519.PrivateKey{}
	editor := func(name string) *contracts.LocalReviewAuthority {
		pub, key, err := ed25519.GenerateKey(nil)
		if err != nil {
			t.Fatal(err)
		}
		keys[name] = key
		return &contracts.LocalReviewAuthority{Principal: name, PublicKey: base64.StdEncoding.EncodeToString(pub)}
	}
	cfg := providerconfig.Empty()
	for _, name := range []string{"left", "right"} {
		cfg.Repositories = append(cfg.Repositories, providerconfig.Repository{Scope: contracts.Scope{ProjectID: name, RepositoryID: "demo", SourceID: "native"}, Allowed: []string{}, Release: &providerconfig.ReleasePolicy{Branch: "main", Strategy: "squash", PolicyEditor: editor(name)}})
	}
	write(t, input, cfg)
	cli("save", "--input", input)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	link, token, stop := startOperatorConsole(t, ctx, factory, "--settings", dir)
	defer stop()
	client := &http.Client{Transport: &http.Transport{}, Timeout: 5 * time.Second}
	defer client.CloseIdleConnections()
	request := func(method string, value any, want int) *http.Response {
		t.Helper()
		var body bytes.Buffer
		if value != nil {
			if err := json.NewEncoder(&body).Encode(value); err != nil {
				t.Fatal(err)
			}
		}
		origin := strings.TrimSuffix(link.String(), "/")
		req, err := http.NewRequestWithContext(ctx, method, origin+"/api/providers", &body)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Origin", origin)
		req.Header.Set("Content-Type", "application/json")
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != want {
			res.Body.Close()
			t.Fatalf("%s settings returned %d, want %d", method, res.StatusCode, want)
		}
		return res
	}
	readback := func() providerconfig.Snapshot {
		var view struct {
			Settings providerconfig.Snapshot `json:"settings"`
		}
		res := request("GET", nil, http.StatusOK)
		defer res.Body.Close()
		if err := json.NewDecoder(res.Body).Decode(&view); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(view.Settings, decode[providerconfig.Snapshot](t, cli("show"))) {
			t.Fatal("CLI and console disagree")
		}
		return view.Settings
	}
	change := struct {
		providerconfig.Snapshot
		Approvals []providerconfig.PolicyApproval `json:"policy_approvals,omitempty"`
	}{Snapshot: readback()}
	left := change.Config.Repositories[0].Release
	left.PolicyEditor = editor("successor")
	left.PilotWindows = 3
	left.Schedule = &providerconfig.PreviewSchedule{EveryWeeks: 1, FirstDate: "2027-01-01", Cutoff: "14:00", TimeZone: "America/Los_Angeles"}
	change.Config.Repositories[1].Release.Branch = "stable"
	write(t, input, change.Config)
	plan := decode[[]providerconfig.PolicyChangePreview](t, cli("plan", "--input", input, "--revision", change.Revision))
	var preview []providerconfig.PolicyChangePreview
	res := request("POST", change, http.StatusOK)
	defer res.Body.Close()
	if json.NewDecoder(res.Body).Decode(&preview) != nil || len(plan) != 2 || !reflect.DeepEqual(preview, plan) {
		t.Fatal("different approval requests")
	}
	save := func(want int) {
		t.Helper()
		request("PUT", change, want).Body.Close()
	}
	save(http.StatusForbidden)
	var original string
	leftIndex := -1
	for i, p := range plan {
		if p.Principal != p.Change.Scope.ProjectID || keys[p.Principal] == nil {
			t.Fatal("approval assigned to wrong editor")
		}
		message, err := base64.StdEncoding.DecodeString(p.Message)
		if err != nil {
			t.Fatal(err)
		}
		signature := base64.StdEncoding.EncodeToString(ed25519.Sign(keys[p.Principal], message))
		if p.Principal == "left" {
			leftIndex, original = i, signature
			signature = base64.StdEncoding.EncodeToString(ed25519.Sign(keys["successor"], message))
		}
		change.Approvals = append(change.Approvals, providerconfig.PolicyApproval{Scope: p.Change.Scope, Signature: signature})
	}
	if leftIndex < 0 || plan[0].Principal == plan[1].Principal {
		t.Fatal("missing repository approval")
	}
	save(http.StatusForbidden)
	change.Approvals[leftIndex].Signature = original
	if readback().Revision != change.Revision {
		t.Fatal("refusal mutated settings")
	}
	save(http.StatusOK)
	save(http.StatusConflict)
	stop()
	link, token, stop = startOperatorConsole(t, ctx, factory, "--settings", dir)
	defer stop()
	after := readback()
	if after.Revision == change.Revision || !reflect.DeepEqual(after.Config, change.Config) {
		t.Fatal("repository policies changed across restart")
	}
}
