package profiles

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestVerifyPreparedProfile(t *testing.T) {
	request, packet := fixture(t)
	bundle, err := Compile(request, packet)
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []string{
		"intact", "missing manifest", "modified instruction", "extra skill", "extra companion",
		"writable file", "linked file", "aliased skills", "other launch", "other policy",
	} {
		t.Run(change, func(t *testing.T) {
			root := t.TempDir()
			if err := os.Chmod(root, 0o700); err != nil {
				t.Fatal(err)
			}
			m, err := Materialize(root, bundle)
			if err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(root, m.Directory)
			write := func(path, content string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(dir, path), []byte(content), 0o400); err != nil {
					t.Fatal(err)
				}
			}
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			expected := bundle
			switch change {
			case "missing manifest":
				must(os.Remove(filepath.Join(dir, "manifest.json")))
			case "modified instruction":
				name := filepath.Join(dir, "instructions.md")
				data, err := os.ReadFile(name)
				must(err)
				must(os.Remove(name))
				data[0] ^= 1
				write("instructions.md", string(data))
			case "extra skill":
				must(os.Mkdir(filepath.Join(dir, "skills", "unapproved"), 0o700))
			case "extra companion":
				write(filepath.Join("skills", m.Skills[0].NativeAlias, "extra"), "")
			case "writable file":
				must(os.Chmod(filepath.Join(dir, "config.toml"), 0o600))
			case "linked file":
				must(os.Link(filepath.Join(dir, "config.toml"), filepath.Join(root, "alias")))
			case "aliased skills":
				must(os.Rename(filepath.Join(dir, "skills"), filepath.Join(dir, "old-skills")))
				must(os.Symlink("old-skills", filepath.Join(dir, "skills")))
			case "other launch", "other policy":
				changed := request
				if change == "other launch" {
					changed.Launch.LaunchID = "another-launch"
				} else {
					changed.PolicySHA256 = contracts.SHA256([]byte("another approved policy"))
				}
				expected, err = Compile(changed, packet)
				must(err)
			}
			verified, err := Verify(root, expected)
			if change == "intact" {
				must(err)
				if verified.Digest != m.Digest {
					t.Fatalf("got digest %q, expected %q", verified.Digest, m.Digest)
				}
				return
			}
			requireCode(t, err, contracts.CodeConflict)
		})
	}
}
