package control

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/operator"
	"golang.org/x/sys/unix"
)

// The installer pins one controller revision. The index points to its single
// consumed trial even after revocation. No caller chooses a directory.
type noticeIndex struct {
	Binding    operator.NoticeBinding `json:"binding"`
	Repository uint64                 `json:"repository,string"`
	Admission  string                 `json:"admission"`
	Trial      trialAdmission         `json:"trial"`
}
type trialAdmission struct {
	Issue    uint64    `json:"issue"`
	Base     string    `json:"base"`
	Revision string    `json:"revision"`
	At       time.Time `json:"at"`
	Paid     int       `json:"paid_requests"`
}

func indexName(b operator.NoticeBinding) string { return "publication-" + b.Installation + ".json" }

func (i noticeIndex) directory() string {
	return fmt.Sprintf("trial-%d-%d", i.Repository, i.Trial.Issue)
}

// Hold the admission inode from before the index becomes visible until all
// effects and journal writes finish. Kernel unlock also covers process death.
func indexTrial(home string, b operator.NoticeBinding, repo uint64, a trialAdmission) (*os.File, error) {
	if !b.Valid() || repo == 0 || a.Issue == 0 || a.Revision != b.Revision || a.Paid != 0 {
		return nil, errRunHold
	}
	root, err := privateInstallRoot(home)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	i := noticeIndex{Binding: b, Repository: repo, Trial: a}
	dir, err := privateInstallRoot(home + "/" + i.directory())
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	f, err := dir.OpenFile("admitted.json", os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, errRunHold
	}
	raw, err := readReleaseFile(dir, "admitted.json", 0600, 4096)
	var check trialAdmission
	if err != nil || jsoninput.Decode(raw, &check) != nil || check != a || unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		f.Close()
		return nil, errRunHold
	}
	i.Admission = contracts.SHA256(raw)
	if ok, e := linkStartupRecord(root, indexName(b), i); !ok || e != nil {
		f.Close()
		return nil, errRunHold
	}
	return f, nil
}

// Only expose identifiers and bounded outcomes, never helper diagnostics.
// A live controller or a verified merge supersedes a previous startup hold.
func retainedNotice(ctx context.Context, root *os.Root, b operator.NoticeBinding) (operator.NoticeView, error) {
	var v operator.NoticeView
	if !b.Valid() {
		return v, errNoStartupRecord
	}
	name := indexName(b)
	if _, err := root.Lstat(name); errors.Is(err, os.ErrNotExist) {
		return v, errNoStartupRecord
	}
	raw, err := readReleaseFile(root, name, 0600, 4096)
	var i noticeIndex
	if err != nil || jsoninput.Decode(raw, &i) != nil || i.Binding != b || i.Repository == 0 || i.Trial.Issue == 0 || i.Trial.Paid != 0 || i.Trial.Revision != b.Revision {
		return v, errRunHold
	}
	dir, err := privateInstallRoot(root.Name() + "/" + i.directory())
	if err != nil {
		return v, errRunHold
	}
	defer dir.Close()
	admission, err := readReleaseFile(dir, "admitted.json", 0600, 4096)
	var check trialAdmission
	if err != nil || contracts.SHA256(admission) != i.Admission || jsoninput.Decode(admission, &check) != nil || check != i.Trial {
		return v, errRunHold
	}
	f, err := dir.OpenFile("admitted.json", os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return v, errRunHold
	}
	defer f.Close()
	if err = unix.Flock(int(f.Fd()), unix.LOCK_SH|unix.LOCK_NB); errors.Is(err, unix.EWOULDBLOCK) {
		return v, operator.ErrNoStartupNotice
	} else if err != nil {
		return v, errRunHold
	}
	v.At = i.Trial.At
	v.Reason = "trial_interrupted"
	v.Trial = &operator.TrialNotice{Issue: i.Trial.Issue, Base: i.Trial.Base, Record: i.Admission}
	if err = projectTrial(ctx, dir, b, &v); err != nil {
		return operator.NoticeView{}, err
	}
	v.ID, err = contracts.Digest([]any{contracts.SHA256(raw), v.Reason, v.Trial})
	if err != nil || !v.ValidFor("") {
		return operator.NoticeView{}, errRunHold
	}
	seen := "seen-publication-" + v.ID + ".json"
	if _, e := root.Lstat(seen); errors.Is(e, os.ErrNotExist) {
		return v, nil
	}
	receipt, err := readReleaseFile(root, seen, 0600, 128)
	if err != nil || string(receipt) != "\""+v.ID+"\"\n" {
		return operator.NoticeView{}, errRunHold
	}
	v.Acknowledged = true
	return v, nil
}

func projectTrial(ctx context.Context, dir *os.Root, b operator.NoticeBinding, v *operator.NoticeView) error {
	t := v.Trial
	var pull contracts.ReviewPullIdentity
	if _, err := dir.Lstat("opened.json"); !errors.Is(err, os.ErrNotExist) {
		raw, e := readReleaseFile(dir, "opened.json", 0600, 4096)
		if e != nil || jsoninput.Decode(raw, &pull) != nil || pull.Validate() != nil || pull.Scope != b.Scope || pull.Base != t.Base {
			return errRunHold
		}
		t.Pull = pull.PullNumber
		t.Head = pull.Head
	}
	if _, err := dir.Lstat(runFile); errors.Is(err, os.ErrNotExist) {
		if _, e := dir.Lstat(runWitness); !errors.Is(e, os.ErrNotExist) {
			return errRunHold
		}
		return nil
	}
	raw, err := readReleaseFile(dir, runFile, 0600, jsoninput.MaxBytes)
	var rec runRecord
	if err != nil || jsoninput.Decode(raw, &rec) != nil || rec.Target.Pull != pull || rec.Target.Installation != b.Installation || rec.Target.Operator != b.OperatorUID {
		return errRunHold
	}
	status, err := (runControls{root: dir, target: rec.Target}).change(ctx, nil)
	if err != nil {
		return errRunHold
	}
	t.Record = contracts.SHA256(raw)
	t.Policy = rec.Target.Policy
	t.Evidence = rec.Target.Evidence
	for _, event := range rec.Events {
		if event.Actor != 0 {
			t.Interventions++
		}
	}
	switch {
	case status.Pending != "":
		v.Reason = "trial_uncertain"
	case status.State == "merged":
		result, e := readReleaseFile(dir, "merged.json", 0600, 256)
		var revision string
		last := rec.Events[len(rec.Events)-1]
		binding, _ := contracts.Digest(rec.Target)
		if e == nil && jsoninput.Decode(result, &revision) == nil && revision != "" && last.Effect == contracts.SHA256([]byte(binding+"/merge")) && last.Receipt == contracts.SHA256([]byte(revision)) {
			return operator.ErrNoStartupNotice
		}
		v.Reason = "trial_uncertain"
	case status.State == "stopped":
		v.Reason = "trial_stopped"
	case status.State == "denied":
		v.Reason = "trial_denied"
	case status.State == "paused":
		v.Reason = "trial_paused"
	}
	return nil
}
