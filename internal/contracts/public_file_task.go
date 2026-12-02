package contracts

import (
	"strings"
	"unicode/utf8"
)

const MaxPublicTaskInstructions = 4096

// PublicFileTask binds one reviewed public coding task to the exact original
// file and an independent check. It contains no candidate output or answers.
type PublicFileTask struct {
	SchemaVersion  int    `json:"schema_version"`
	File           string `json:"file"`
	PreimageSHA256 string `json:"preimage_sha256"`
	Instructions   string `json:"instructions"`
	CheckSHA256    string `json:"check_sha256"`
}

func (t PublicFileTask) Validate() error {
	if t.SchemaVersion != Version || !ValidProposalPath(t.File) ||
		!IsDigest(t.PreimageSHA256) || !IsDigest(t.CheckSHA256) ||
		strings.TrimSpace(t.Instructions) == "" || len(t.Instructions) > MaxPublicTaskInstructions ||
		!utf8.ValidString(t.Instructions) || strings.ContainsFunc(t.Instructions, func(r rune) bool {
		return r != '\n' && r != '\t' && (r < 32 || r == 127)
	}) {
		return Reject(CodeInvalid, "public file task requires an exact file, preimage, instructions and independent check")
	}
	return nil
}

// ValidProposalPath accepts a literal relative Git path without pathspecs.
func ValidProposalPath(name string) bool {
	if len(name) > 240 {
		return false
	}
	for _, component := range strings.Split(name, "/") {
		if component == "" || strings.HasPrefix(component, ".") || strings.HasPrefix(component, "-") {
			return false
		}
		for _, ch := range component {
			if !((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || strings.ContainsRune("._-", ch)) {
				return false
			}
		}
	}
	return true
}
