package profiles

import (
	"cmp"
	"encoding/json"
	"slices"
	"strings"
	"unicode"

	resolved "github.com/joel-n6/NW-Agentic-Software-Factory/internal/context"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func compileSkills(packet resolved.Packet, subjectRevision string, claude bool) ([]Skill, []file, error) {
	skills := make([]Skill, 0, len(packet.Skills))
	files := make([]file, 0, len(packet.Skills))
	seen := make(map[string]bool, len(packet.Skills))
	for _, skill := range packet.Skills {
		var prefix string
		switch skill.Scope {
		case "factory":
			prefix = "skills/factory/"
			if skill.Citation.Scope != packet.Role.Citation.Scope ||
				skill.Citation.Revision != packet.Role.Citation.Revision {
				return nil, nil, contracts.Reject(contracts.CodeInvalid, "factory skill does not match the trusted factory role pin")
			}
		case "project":
			prefix = ".factory/skills/"
			if skill.Citation.Scope != packet.Subject ||
				skill.Citation.Revision != subjectRevision {
				return nil, nil, contracts.Reject(contracts.CodeInvalid, "project skill does not match the enrolled project pin")
			}
		default:
			return nil, nil, contracts.Reject(contracts.CodeInvalid, "unknown skill scope")
		}
		if skill.Citation.Path != prefix+skill.Name+"/SKILL.md" ||
			skill.Citation.SHA256 != contracts.SHA256([]byte(skill.Content)) {
			return nil, nil, contracts.Reject(contracts.CodeInvalid, "resolved skill content does not match its citation")
		}
		alias := skill.Scope + "-" + skill.Name
		if len(alias) > 64 {
			alias = strings.TrimRight(alias[:47], "-") + "-" + contracts.SHA256([]byte(alias))[:16]
		}
		if seen[alias] {
			return nil, nil, contracts.Reject(contracts.CodeInvalid, "conflicting native skill alias")
		}
		seen[alias] = true
		content, err := renderSkill(skill, alias, claude)
		if err != nil {
			return nil, nil, err
		}
		path := "skills/" + alias + "/SKILL.md"
		hash := contracts.SHA256([]byte(content))
		compiled := Skill{
			Scope: skill.Scope, Name: skill.Name, NativeAlias: alias, Source: skill.Citation,
			EffectivePath: path, EffectiveSHA256: hash,
		}
		if claude {
			if len(content) > resolved.MaxBlobBytes {
				return nil, nil, contracts.Reject(contracts.CodeInvalid, "rendered Claude skill exceeds the input byte limit")
			}
			compiled.BodySHA256 = claudeSkillBodySHA256(content)
		}
		skills = append(skills, compiled)
		files = append(files, file{path: path, content: content})
	}
	slices.SortFunc(skills, func(a, b Skill) int { return cmp.Compare(a.NativeAlias, b.NativeAlias) })
	return skills, files, nil
}

// Support the narrow portable name/description form. Native extensions or
// companion files require a separate review and a versioned compiler change.
func renderSkill(skill resolved.Skill, alias string, claude bool) (string, error) {
	const frontmatter = "\n---\n"
	err := contracts.Reject(contracts.CodeInvalid, "skill must declare just a matching name and a single-line description")
	text := strings.TrimPrefix(strings.ReplaceAll(skill.Content, "\r\n", "\n"), "\ufeff")
	if !strings.HasPrefix(text, "---\n") {
		return "", err
	}
	header, body, ok := strings.Cut(text[4:], frontmatter)
	if !ok || strings.TrimSpace(body) == "" {
		return "", err
	}
	fields := strings.Split(header, "\n")
	if len(fields) != 2 {
		return "", err
	}
	name, description := "", ""
	for _, field := range fields {
		key, value, ok := strings.Cut(field, ": ")
		if !ok {
			return "", err
		}
		switch key {
		case "name":
			name = value
		case "description":
			description = strings.TrimSpace(value)
			if strings.HasPrefix(description, "\"") {
				if err := json.Unmarshal([]byte(description), &description); err != nil {
					return "", contracts.Reject(contracts.CodeInvalid, "skill description has invalid quoting")
				}
			} else if description != "" && (strings.ContainsRune("'|>[{]}#&*!%@", rune(description[0])) ||
				strings.HasPrefix(description, "- ") || strings.HasPrefix(description, "? ") ||
				strings.HasPrefix(description, ": ") || json.Valid([]byte(description))) {
				return "", contracts.Reject(contracts.CodeInvalid, "skill description requires plain text or a JSON-quoted string")
			}
		default:
			return "", err
		}
	}
	description = strings.TrimSpace(description)
	if name != skill.Name || description == "" || len(description) > 1024 ||
		strings.ContainsFunc(description, unicode.IsControl) {
		return "", err
	}
	if claude {
		if !validClaudeStaticText(description) || !validClaudeStaticText(body) {
			return "", contracts.Reject(contracts.CodeInvalid, "Claude reviewer skills must use static text without expansions or native delimiters")
		}
		trimmed := trimClaudeSkillBody(body)
		if strings.TrimSpace(trimmed) != trimmed {
			return "", contracts.Reject(contracts.CodeInvalid, "Claude reviewer skill body edges support only ASCII space, tab, and newline")
		}
	}
	encoded, encodeErr := json.Marshal(description)
	if encodeErr != nil {
		return "", encodeErr
	}
	return "---\nname: " + alias + "\ndescription: " + string(encoded) + "\n---\n" + body, nil
}
