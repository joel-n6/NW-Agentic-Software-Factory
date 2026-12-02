package context

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
)

const (
	assemblyTimeout = 30 * time.Second
	factorySkillDir = "skills/factory"
	projectSkillDir = ".factory/skills"
)

type assembler struct {
	config Config
	pins   map[contracts.Scope]Pin
	grants map[contracts.Scope]ReadGrant
	git    map[contracts.Scope]gitReader
	packet Packet
	bytes  int
}

// Assemble resolves an immutable role and skills, then retrieves only context
// permitted by the trusted config. Requested text and retrieved blobs remain data.
func Assemble(ctx context.Context, cfg Config, req Request) (Packet, error) {
	ctx, cancel := context.WithTimeout(ctx, assemblyTimeout)
	defer cancel()

	a, err := newAssembler(cfg)
	if err != nil {
		return Packet{}, err
	}
	sources, terms, err := a.sources(req)
	if err != nil {
		return Packet{}, err
	}
	a.packet.Query = req.Query
	if err := a.resolveProfiles(ctx); err != nil {
		return Packet{}, err
	}
	for _, source := range sources {
		result, err := a.resolveSource(ctx, source, terms)
		if err != nil {
			return Packet{}, err
		}
		a.packet.Results = append(a.packet.Results, result)
	}
	a.rankAndBudget()
	a.packet.Digest, err = contracts.Digest(a.packet)
	return a.packet, err
}

func newAssembler(cfg Config) (*assembler, error) {
	if err := validateConfig(cfg); err != nil {
		return nil, err
	}
	a := &assembler{
		config: cfg, pins: make(map[contracts.Scope]Pin), grants: make(map[contracts.Scope]ReadGrant),
		git: make(map[contracts.Scope]gitReader),
		packet: Packet{
			SchemaVersion: Version, Subject: cfg.Subject, Skills: []Skill{}, Results: []Result{},
		},
	}
	for _, pin := range cfg.Repositories {
		a.pins[pin.Scope] = pin
	}
	for _, grant := range cfg.ReadGrants {
		a.grants[grant.To] = grant
	}
	return a, nil
}

func (a *assembler) sources(req Request) ([]Source, []string, error) {
	if req.SchemaVersion != Version || len(req.Sources) > MaxSources || len(req.Query) > 256 || !validText(req.Query) {
		return nil, nil, contracts.Reject(contracts.CodeInvalid, "unsupported context request or source/query limit exceeded")
	}
	terms := lexicalTerms(req.Query)
	if len(terms) > 16 || (strings.TrimSpace(req.Query) != "" && len(terms) == 0) {
		return nil, nil, contracts.Reject(contracts.CodeInvalid, "lexical query must contain between 1 and 16 distinct words, or be empty")
	}
	sources := req.Sources
	if len(sources) == 0 {
		for _, path := range a.pins[a.config.Subject].ContextPaths {
			sources = append(sources, Source{Scope: a.config.Subject, Path: path})
		}
	}
	seen := make(map[Source]bool, len(sources))
	for _, source := range sources {
		if err := source.Scope.Validate(); err != nil {
			return nil, nil, err
		}
		key := Source{Scope: source.Scope, Path: source.Path}
		if !validPath(source.Path) || (source.Revision != "" && !validRevision(source.Revision)) || seen[key] {
			return nil, nil, contracts.Reject(contracts.CodeInvalid, "invalid or duplicate requested context source")
		}
		seen[key] = true
	}
	return sources, terms, nil
}

func (a *assembler) resolveProfiles(ctx context.Context) error {
	factory, err := openGit(ctx, a.config.Factory)
	if err != nil {
		return err
	}
	rolePath := "profiles/roles/" + a.config.Role + ".json"
	data, citation, err := requiredBlob(ctx, factory, a.config.Factory, rolePath)
	if err != nil {
		return err
	}
	definition := RoleDefinition{}
	if err := jsoninput.Decode(data, &definition); err != nil {
		return err
	}
	expectedAccess := "read-only"
	if definition.ID == Builder {
		expectedAccess = "candidate-write"
	}
	if definition.SchemaVersion != Version || definition.ID != a.config.Role ||
		definition.WorktreeAccess != expectedAccess || strings.TrimSpace(definition.Instructions) == "" ||
		!validText(definition.Instructions) {
		return contracts.Reject(contracts.CodeInvalid, "pinned role definition does not match the configured role")
	}
	a.packet.Role = Role{RoleDefinition: definition, Citation: citation}
	a.bytes = len(data)

	if err := a.resolveSkills(ctx, factory, a.config.Factory, "factory", factorySkillDir); err != nil {
		return err
	}
	pin := a.pins[a.config.Subject]
	if len(pin.Skills) == 0 {
		return nil
	}
	project, err := a.reader(ctx, pin)
	if err != nil {
		return err
	}
	return a.resolveSkills(ctx, project, pin, "project", projectSkillDir)
}

func (a *assembler) resolveSkills(ctx context.Context, reader gitReader, pin Pin, scope, directory string) error {
	names := slices.Clone(pin.Skills)
	slices.Sort(names)
	for _, name := range names {
		path := directory + "/" + name + "/SKILL.md"
		content, citation, err := requiredBlob(ctx, reader, pin, path)
		if err != nil {
			return err
		}
		if strings.TrimSpace(string(content)) == "" || !validText(string(content)) {
			return contracts.Reject(contracts.CodeInvalid, "pinned skill must contain readable text")
		}
		if a.bytes+len(content) > MaxContentBytes {
			return contracts.Reject(contracts.CodeInvalid, "required role and skill content exceeds the packet byte budget")
		}
		a.packet.Skills = append(a.packet.Skills, Skill{Scope: scope, Name: name, Content: string(content), Citation: citation})
		a.bytes += len(content)
	}
	return nil
}

func requiredBlob(ctx context.Context, reader gitReader, pin Pin, path string) ([]byte, Citation, error) {
	content, status, citation, err := reader.read(ctx, pin, path)
	if err != nil {
		return nil, Citation{}, err
	}
	if status != Available {
		return nil, Citation{}, contracts.Reject(contracts.CodeInvalid,
			fmt.Sprintf("required role or skill %s is %s", path, status))
	}
	return content, *citation, nil
}

func (a *assembler) reader(ctx context.Context, pin Pin) (gitReader, error) {
	reader, found := a.git[pin.Scope]
	if found {
		return reader, nil
	}
	reader, err := openGit(ctx, pin)
	if err == nil {
		a.git[pin.Scope] = reader
	}
	return reader, err
}

func (a *assembler) resolveSource(ctx context.Context, source Source, terms []string) (Result, error) {
	result := Result{Source: source, Status: Denied}
	pin, exists := a.pins[source.Scope]
	if !exists || !slices.Contains(pin.ContextPaths, source.Path) {
		return result, nil
	}
	if source.Scope != a.config.Subject && !slices.Contains(a.grants[source.Scope].Paths, source.Path) {
		return result, nil
	}
	if source.Revision != "" && source.Revision != pin.Revision {
		result.Status = Stale
		return result, nil
	}
	result.Source.Revision = pin.Revision
	reader, err := a.reader(ctx, pin)
	if err != nil {
		return Result{}, err
	}
	content, status, citation, err := reader.read(ctx, pin, source.Path)
	if err != nil {
		return Result{}, err
	}
	result.Status, result.Citation = status, citation
	if status != Available {
		return result, nil
	}
	result.MatchScore = matchScore(terms, source.Path, string(content))
	if len(terms) != 0 && result.MatchScore == 0 {
		result.Status = Unmatched
		return result, nil
	}
	result.Content = string(content)
	return result, nil
}

func (a *assembler) rankAndBudget() {
	slices.SortFunc(a.packet.Results, func(x, y Result) int {
		if score := cmp.Compare(y.MatchScore, x.MatchScore); score != 0 {
			return score
		}
		for _, pair := range [][2]string{
			{x.Source.Scope.ProjectID, y.Source.Scope.ProjectID},
			{x.Source.Scope.RepositoryID, y.Source.Scope.RepositoryID},
			{x.Source.Scope.SourceID, y.Source.Scope.SourceID},
			{x.Source.Path, y.Source.Path},
		} {
			if order := cmp.Compare(pair[0], pair[1]); order != 0 {
				return order
			}
		}
		return 0
	})
	for i := range a.packet.Results {
		result := &a.packet.Results[i]
		if a.bytes+len(result.Content) > MaxContentBytes {
			result.Content = ""
			result.Status = BudgetExceeded
		}
		a.bytes += len(result.Content)
	}
}

func lexicalTerms(query string) []string {
	words := strings.FieldsFunc(strings.ToLower(query), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	})
	slices.Sort(words)
	return slices.Compact(words)
}

func matchScore(terms []string, path, text string) int {
	content := strings.ToLower(path + "\n" + text)
	score := 0
	for _, term := range terms {
		if strings.Contains(content, term) {
			score++
		}
	}
	return score
}
