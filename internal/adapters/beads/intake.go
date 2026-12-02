// Package beads reads ready work and exact issues from the qualified Beads
// and Dolt profile. It has no task ownership or admission authority.
package beads

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"io"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

const (
	Version        = 1
	BeadsVersion   = "1.3.4"
	DoltVersion    = "2.7.3"
	BeadsSHA256    = "e657e1f04aedcb4188d923d49cda1f3477aba94175eaae8c4c611fbb04f6fdb7"
	MaxReady       = 32
	MaxSources     = 16
	MaxOutputBytes = 128 * 1024
)

// Config and its source workspaces are provided by the trusted operator.
type Config struct {
	SchemaVersion   int      `json:"schema_version"`
	BeadsExecutable string   `json:"beads_executable"`
	Sources         []Source `json:"sources"`
}

type Source struct {
	Scope          contracts.Scope `json:"scope"`
	Workspace      string          `json:"workspace"`
	BeadsProjectID string          `json:"beads_project_id"`
	Port           int             `json:"port"`
	Database       string          `json:"database"`
}

// Issue is a bounded projection. Free-form fields are task data.
type Issue struct {
	ID                 string     `json:"id"`
	Title              string     `json:"title"`
	Status             string     `json:"status"`
	Assignee           string     `json:"assignee,omitempty"`
	Priority           int        `json:"priority"`
	Type               string     `json:"issue_type"`
	Revision           string     `json:"revision,omitempty"`
	Description        string     `json:"description,omitempty"`
	AcceptanceCriteria string     `json:"acceptance_criteria,omitempty"`
	UpdatedAt          time.Time  `json:"updated_at"`
	DeferUntil         *time.Time `json:"defer_until,omitempty"`
}

type Result struct {
	SchemaVersion int             `json:"schema_version"`
	Scope         contracts.Scope `json:"scope"`
	BeadsVersion  string          `json:"beads_version"`
	DoltVersion   string          `json:"dolt_version"`
	Mode          string          `json:"mode"`
	Issues        []Issue         `json:"issues"`
}

type reader func(context.Context, Source, ...string) ([]byte, error)

type Intake struct {
	sources map[contracts.Scope]Source
	call    reader
}

// Open checks the qualified binary before it starts any Beads process.
func Open(cfg Config) (*Intake, error) {
	sources, err := validateConfig(cfg)
	if err != nil {
		return nil, err
	}
	if err := qualifyExecutable(cfg.BeadsExecutable); err != nil {
		return nil, err
	}
	return &Intake{sources: sources, call: cliReader(cfg.BeadsExecutable, qualifyExecutable)}, nil
}

func (i *Intake) Ready(ctx context.Context, scope contracts.Scope) (Result, error) {
	return i.read(ctx, scope, "")
}

func (i *Intake) Show(ctx context.Context, scope contracts.Scope, id string) (Result, error) {
	if !issueID.MatchString(id) {
		return Result{}, contracts.Reject(contracts.CodeInvalid, "show requires one explicit Beads issue ID")
	}
	return i.read(ctx, scope, id)
}

var (
	databaseName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)
	issueID      = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,127}$`)
)

func validateConfig(cfg Config) (map[contracts.Scope]Source, error) {
	if cfg.SchemaVersion != Version || !absolute(cfg.BeadsExecutable) || len(cfg.Sources) < 1 || len(cfg.Sources) > MaxSources {
		return nil, contracts.Reject(contracts.CodeInvalid, "unsupported intake config or source count")
	}
	type endpoint struct {
		port int
		name string
	}
	sources := make(map[contracts.Scope]Source, len(cfg.Sources))
	routes := make(map[endpoint]bool, len(cfg.Sources))
	workspaces := make(map[string]bool, len(cfg.Sources))
	projectIDs := make(map[string]bool, len(cfg.Sources))
	for _, s := range cfg.Sources {
		if err := s.Scope.Validate(); err != nil {
			return nil, err
		}
		if !absolute(s.Workspace) || s.Port < 1024 || s.Port > 65535 ||
			!databaseName.MatchString(s.Database) || !issueID.MatchString(s.BeadsProjectID) {
			return nil, contracts.Reject(contracts.CodeInvalid, "source requires a canonical workspace, Beads project ID and private loopback Dolt route")
		}
		key := endpoint{s.Port, s.Database}
		if _, found := sources[s.Scope]; found || routes[key] || workspaces[s.Workspace] || projectIDs[s.BeadsProjectID] {
			return nil, contracts.Reject(contracts.CodeConflict, "duplicate Beads source scope, workspace, project ID or route")
		}
		sources[s.Scope] = s
		routes[key], workspaces[s.Workspace], projectIDs[s.BeadsProjectID] = true, true, true
	}
	return sources, nil
}

func absolute(path string) bool {
	return filepath.IsAbs(path) && filepath.Clean(path) == path && path != string(filepath.Separator)
}

func (i *Intake) read(ctx context.Context, scope contracts.Scope, id string) (Result, error) {
	source, ok := i.sources[scope]
	if !ok {
		return Result{}, contracts.Reject(contracts.CodeInvalid, "Beads source scope is not enrolled")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if err := i.verify(ctx, source); err != nil {
		return Result{}, err
	}
	args := []string{"ready", "--unassigned", "--limit", "32", "--brief"}
	if id != "" {
		args = []string{"show", "--id", id}
	}
	data, err := i.call(ctx, source, args...)
	if err != nil {
		return Result{}, err
	}
	var issues []Issue
	if err := parse(data, &issues); err != nil || issues == nil || len(issues) > MaxReady ||
		(id != "" && (len(issues) != 1 || issues[0].ID != id)) {
		return Result{}, contracts.Reject(contracts.CodeConflict, "Beads response does not match the requested issue or ready list")
	}
	seen := make(map[string]bool, len(issues))
	for _, issue := range issues {
		if !issueID.MatchString(issue.ID) || issue.Status == "" || issue.UpdatedAt.IsZero() || seen[issue.ID] ||
			(id == "" && (issue.Status != "open" || issue.Assignee != "")) {
			return Result{}, contracts.Reject(contracts.CodeConflict, "Beads returned an invalid or ineligible issue")
		}
		seen[issue.ID] = true
	}
	return Result{
		SchemaVersion: Version, Scope: scope, BeadsVersion: BeadsVersion, DoltVersion: DoltVersion,
		Mode: "read-only", Issues: issues,
	}, nil
}

const metadataQuery = "SELECT DATABASE() AS database_name, DOLT_VERSION() AS dolt_version"

func (i *Intake) verify(ctx context.Context, source Source) error {
	var route struct {
		SchemaVersion int    `json:"schema_version"`
		Backend       string `json:"backend"`
		Database      string `json:"database"`
		Host          string `json:"host"`
		Port          int    `json:"port"`
		User          string `json:"user"`
		Connected     *bool  `json:"connection_ok"`
		Embedded      *bool  `json:"embedded"`
		SharedServer  *bool  `json:"shared_server"`
		TLS           *bool  `json:"tls"`
	}
	if err := i.probe(ctx, source, &route, "dolt", "show"); err != nil {
		return err
	}
	if route.SchemaVersion != Version || route.Backend != "dolt" || route.Database != source.Database ||
		route.Host != "127.0.0.1" || route.Port != source.Port || route.User != "root" || route.Connected == nil ||
		!isFalse(route.Embedded) || !isFalse(route.SharedServer) || !isFalse(route.TLS) {
		return contracts.Reject(contracts.CodeConflict, "Beads effective route does not match the qualified external loopback profile")
	}
	if !*route.Connected {
		return contracts.Reject(contracts.CodeUnknown, "the enrolled Dolt endpoint did not accept the qualified connection")
	}
	var versions []struct {
		Database string `json:"database_name"`
		Version  string `json:"dolt_version"`
	}
	if err := i.probe(ctx, source, &versions, "sql", metadataQuery); err != nil {
		return err
	}
	if len(versions) != 1 || versions[0].Database != source.Database || versions[0].Version != DoltVersion {
		return contracts.Reject(contracts.CodeConflict, "Dolt endpoint database or release is outside the qualified tuple")
	}
	var info struct {
		SchemaVersion int    `json:"schema_version"`
		Mode          string `json:"mode"`
		Schema        struct {
			Version string `json:"schema_version"`
		} `json:"schema"`
	}
	if err := i.probe(ctx, source, &info, "info", "--schema"); err != nil {
		return err
	}
	if info.SchemaVersion != Version || info.Mode != "direct" || info.Schema.Version != BeadsVersion {
		return contracts.Reject(contracts.CodeConflict, "Beads schema report or workspace mode is outside the qualified tuple")
	}
	return nil
}

func (i *Intake) probe(ctx context.Context, source Source, out any, args ...string) error {
	raw, err := i.call(ctx, source, args...)
	if err != nil {
		return err
	}
	return parse(raw, out)
}

func isFalse(v *bool) bool { return v != nil && !*v }

func parse(data []byte, out any) error {
	if len(data) > MaxOutputBytes {
		return contracts.Reject(contracts.CodeUnknown, "Beads returned an oversized response")
	}
	// The JSON tokenizer rejects duplicate keys and invalid UTF-8 throughout
	// the document. The projection check also rejects alternate spellings of
	// fields the adapter consumes without constraining unrelated upstream keys.
	d := jsontext.NewDecoder(bytes.NewReader(data))
	if err := checkProjectionKeys(d, reflect.TypeOf(out).Elem()); err != nil {
		return contracts.Reject(contracts.CodeUnknown, "Beads returned an invalid or ambiguous response")
	}
	if _, err := d.ReadToken(); err != io.EOF {
		return contracts.Reject(contracts.CodeUnknown, "Beads returned unexpected trailing output")
	}
	if err := json.Unmarshal(data, out); err != nil {
		return contracts.Reject(contracts.CodeUnknown, "Beads returned an invalid response")
	}
	return nil
}

func checkProjectionKeys(d *jsontext.Decoder, projection reflect.Type) error {
	switch {
	case d.PeekKind() == '{' && projection.Kind() == reflect.Struct:
		if _, err := d.ReadToken(); err != nil {
			return err
		}
		for d.PeekKind() == '"' {
			key, err := d.ReadToken()
			if err != nil {
				return err
			}
			var fieldType reflect.Type
			for field := range projection.Fields() {
				name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
				if strings.EqualFold(name, key.String()) {
					if key.String() != name {
						return contracts.Reject(contracts.CodeUnknown, "non-canonical Beads field spelling")
					}
					fieldType = field.Type
					break
				}
			}
			if fieldType != nil {
				err = checkProjectionKeys(d, fieldType)
			} else {
				err = d.SkipValue()
			}
			if err != nil {
				return err
			}
		}
	case d.PeekKind() == '[' && projection.Kind() == reflect.Slice:
		if _, err := d.ReadToken(); err != nil {
			return err
		}
		for kind := d.PeekKind(); kind != ']' && kind != 0; kind = d.PeekKind() {
			if err := checkProjectionKeys(d, projection.Elem()); err != nil {
				return err
			}
		}
	default:
		return d.SkipValue()
	}
	_, err := d.ReadToken()
	return err
}
