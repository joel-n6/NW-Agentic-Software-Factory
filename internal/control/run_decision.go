package control

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"golang.org/x/sys/unix"
)

// One immutable target per admitted pull. These fields are derived from the
// controller's records, never from a browser. A changed target requires a
// separately admitted run. The journal conveys no publication authority.
type runTarget struct {
	References   contracts.TrialReferences    `json:"references,omitzero"`
	Pull         contracts.ReviewPullIdentity `json:"pull"`
	Installation string                       `json:"installation"`
	Run          string                       `json:"run"`
	Policy       string                       `json:"policy"`
	Grant        string                       `json:"grant"`
	Evidence     string                       `json:"evidence"`
	Operator     uint32                       `json:"operator"`
	Expires      time.Time                    `json:"expires"`
}

func (t runTarget) valid() bool {
	return (t.References == (contracts.TrialReferences{}) || t.References.Valid() && t.References.Checks[4] == "" && t.References.Checks[5] == "" && t.References.Checks[6] == "") && t.Pull.Validate() == nil && t.Operator != 0 && t.Operator != ^uint32(0) &&
		!t.Expires.IsZero() && t.Expires.Location() == time.UTC &&
		contracts.IsDigest(t.Installation) && contracts.IsDigest(t.Run) &&
		contracts.IsDigest(t.Policy) && contracts.IsDigest(t.Grant) && contracts.IsDigest(t.Evidence)
}

// A sequence number is scoped by the digest of the entire target. Actor
// comes from the authenticated peer, never a caller-supplied account field.
type runChange struct {
	Binding  string `json:"binding"`
	Sequence int    `json:"sequence"`
	Actor    uint32 `json:"actor"`
	Request  string `json:"request"`
	Action   string `json:"action"`
	Effect   string `json:"effect"`
	Receipt  string `json:"receipt"`
}

type runRecord struct {
	Target runTarget   `json:"target"`
	Events []runChange `json:"events"`
}

type runStatus struct {
	State    string
	Sequence int
	Pending  string
}

const (
	runFile    = "run-decisions.json"
	runWitness = "run-decisions.sha256"
	maxChanges = 96
)

var errRunHold = errors.New("run held: reconcile the current decision and outstanding effects")

// Controller-only effect records use actor zero. The operator path only
// accepts the four control actions. An observation resolves one reservation
// even when the operator stopped the run while the request was in flight.
func (s *runStatus) apply(t runTarget, c runChange) error {
	if c.Sequence != s.Sequence || !contracts.IsDigest(c.Request) {
		return errRunHold
	}
	if c.Actor == 0 {
		switch c.Action {
		case "reserve":
			if s.State != "running" || s.Pending != "" || !contracts.IsDigest(c.Effect) || c.Receipt != "" {
				return errRunHold
			}
			s.Pending = c.Effect
		case "observed", "merged":
			if s.Pending == "" || c.Effect != s.Pending || !contracts.IsDigest(c.Receipt) {
				return errRunHold
			}
			s.Pending = ""
			if c.Action == "merged" {
				s.State = "merged"
			}
		default:
			return errRunHold
		}
	} else {
		if c.Actor != t.Operator || c.Effect != "" || c.Receipt != "" {
			return errRunHold
		}
		switch c.Action {
		case "pause":
			if s.State != "running" {
				return errRunHold
			}
			s.State = "paused"
		case "resume":
			if s.State != "paused" || s.Pending != "" {
				return errRunHold
			}
			s.State = "running"
		case "deny", "stop":
			if s.State != "running" && s.State != "paused" {
				return errRunHold
			}
			if c.Action == "deny" {
				s.State = "denied"
			} else {
				s.State = "stopped"
			}
		default:
			return errRunHold
		}
	}
	s.Sequence++
	return nil
}

// Initialize during admission only. Never recreate a missing journal when
// reading status or processing a reply.
func initializeRunRecord(root *os.Root, t runTarget) error {
	if root == nil || !t.valid() {
		return errRunHold
	}
	info, err := root.Stat(".")
	if err != nil || !info.IsDir() || !ownedMode(info, 0700) {
		return errRunHold
	}
	if _, err := root.Lstat(runFile); !errors.Is(err, os.ErrNotExist) {
		return errRunHold
	}
	w, err := root.OpenFile(runWitness, os.O_CREATE|os.O_EXCL|os.O_RDWR|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return errRunHold
	}
	defer w.Close()
	return saveRunRecord(root, w, runRecord{Target: t, Events: []runChange{}})
}

func saveRunRecord(root *os.Root, w *os.File, r runRecord) error {
	data, err := json.Marshal(r)
	if err != nil || len(data) > jsoninput.MaxBytes {
		return errRunHold
	}
	return saveWitnessedFile(root, w, runFile, ".decision-", data)
}

type runControls struct {
	root   *os.Root
	target runTarget
	// Controller-supplied checks refresh live scope, authority, budget,
	// evidence, reviews and protections. No check may issue a write.
	revalidate func(context.Context, runTarget) error
}

// A duplicate operator decision returns the original receipt. In contrast,
// a reservation must never return success twice, even with the same ID.
func (r runControls) decide(ctx context.Context, uid uint32, version int, binding, request, action string) (runStatus, error) {
	if uid == 0 || uid != r.target.Operator {
		return runStatus{}, errRunHold
	}
	return r.change(ctx, &runChange{Binding: binding, Sequence: version, Request: request, Actor: uid, Action: action})
}

var errRefreshRun = errors.New("run paused during verification")

func (r runControls) change(ctx context.Context, c *runChange) (runStatus, error) {
	var zero runStatus
	if r.root == nil || !r.target.valid() || ctx.Err() != nil {
		return zero, errRunHold
	}
	lock, err := r.root.Open(".")
	if err != nil {
		return zero, errRunHold
	}
	defer lock.Close()
	info, err := lock.Stat()
	if err != nil || !info.IsDir() || !ownedMode(info, 0700) {
		return zero, errRunHold
	}
	// A console refresh may briefly overlap a reservation. Wait only for
	// local contention, never retry a mutation or a remote operation.
	for attempt := 0; ; attempt++ {
		err = unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, unix.EWOULDBLOCK) || attempt >= 40 {
			return zero, errRunHold
		}
		select {
		case <-ctx.Done():
			return zero, errRunHold
		case <-time.After(5 * time.Millisecond):
		}
	}
	if ctx.Err() != nil {
		return zero, errRunHold
	}
	raw, err := readReleaseFile(r.root, runFile, 0600, jsoninput.MaxBytes)
	if err != nil {
		return zero, errRunHold
	}
	witness, err := readReleaseFile(r.root, runWitness, 0600, 64)
	var record runRecord
	if err != nil || string(witness) != contracts.SHA256(raw) || jsoninput.Decode(raw, &record) != nil || record.Target != r.target || len(record.Events) > maxChanges {
		return zero, errRunHold
	}
	binding, err := contracts.Digest(r.target)
	if err != nil || (c != nil && c.Binding != binding) {
		return zero, errRunHold
	}
	s := runStatus{State: "running"}
	ids, effects := map[string]bool{}, map[string]bool{}
	var replay runStatus
	for _, prior := range record.Events {
		if prior.Binding != binding || ids[prior.Request] || prior.Action == "reserve" && effects[prior.Effect] || s.apply(r.target, prior) != nil {
			return zero, errRunHold
		}
		ids[prior.Request] = true
		if prior.Action == "reserve" {
			effects[prior.Effect] = true
		}
		if c != nil && prior.Request == c.Request {
			if prior.Actor == 0 || c.Actor != prior.Actor || c.Sequence != prior.Sequence || c.Action != prior.Action || c.Effect != "" || c.Receipt != "" {
				return zero, errRunHold
			}
			replay = s
		}
	}
	if c == nil {
		return s, nil
	}
	if replay.Sequence > 0 {
		return replay, nil
	}
	next := *c
	// A confirmed outcome belongs to its unique pending effect. Attach it
	// under this lock even if the operator stopped the run during the write.
	if next.Actor == 0 && next.Sequence == -1 && (next.Action == "observed" || next.Action == "merged") {
		next.Sequence = s.Sequence
	}
	if next.Actor == 0 && next.Action == "reserve" && next.Sequence >= 0 && next.Sequence < s.Sequence {
		for _, event := range record.Events[next.Sequence:] {
			if event.Action != "pause" && event.Action != "resume" {
				return zero, errRunHold
			}
		}
		return zero, errRefreshRun
	}
	// Leave room to record a terminal decision and the outcome of an
	// outstanding reservation, even after repeated pause and resume cycles.
	if s.Sequence >= maxChanges-3 && (next.Action == "pause" || next.Action == "resume" || next.Action == "reserve") {
		return zero, errRunHold
	}
	if s.Sequence >= maxChanges || next.Action == "reserve" && effects[next.Effect] || s.apply(r.target, next) != nil {
		return zero, errRunHold
	}
	if next.Action == "resume" || next.Action == "reserve" {
		if r.revalidate == nil || !time.Now().Before(r.target.Expires) || r.revalidate(ctx, r.target) != nil || !time.Now().Before(r.target.Expires) {
			return zero, errRunHold
		}
	}
	if ctx.Err() != nil {
		return zero, errRunHold
	}
	w, err := r.root.OpenFile(runWitness, os.O_RDWR|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return zero, errRunHold
	}
	defer w.Close()
	record.Events = append(record.Events, next)
	if err := saveRunRecord(r.root, w, record); err != nil {
		return zero, errRunHold
	}
	return s, nil
}
