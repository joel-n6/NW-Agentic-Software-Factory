package control

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/operator"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
)

// ServeStartupNotices is a separate service mode. It never invokes trial
// admission, starts an agent or acquires provider or publisher credentials.
func ServeStartupNotices(ctx context.Context) error {
	endpoint, err := operator.OpenNoticeEndpoint()
	if err != nil {
		return err
	}
	b := endpoint.Binding()
	if err := checkNoticeController(reviewHome, b); err != nil {
		return err
	}
	return endpoint.Listen(ctx, func(request context.Context, id string, claim bool) (operator.NoticeView, error) {
		if err := checkNoticeController(reviewHome, b); err != nil {
			return operator.NoticeView{}, err
		}
		if claim {
			return claimAnnouncement(request, reviewHome, b, id)
		}
		return lookupStartupNotice(request, reviewHome, b, id)
	})
}

func checkNoticeController(home string, b operator.NoticeBinding) error {
	if os.Geteuid() == 0 || os.Getuid() != int(b.ServiceUID) || os.Geteuid() != os.Getuid() {
		return providerconfig.ErrDenied
	}
	root, err := privateInstallRoot(home)
	if err != nil {
		return err
	}
	defer root.Close()
	var c trialController
	if jsoninput.LoadPinned(filepath.Join(home, "controller.json"), b.Installation, &c) != nil || c.Scope != b.Scope || c.Revision != b.Revision {
		return providerconfig.ErrConflict
	}
	return nil
}

func lookupStartupNotice(ctx context.Context, home string, b operator.NoticeBinding, id string) (operator.NoticeView, error) {
	c := trialController{Scope: b.Scope, Revision: b.Revision}
	if id != "" {
		err := providerconfig.GuardNoticeReceipt(ctx, home, b.Revision, func(root *os.Root) error {
			v, e := retainedNotice(ctx, root, b)
			if errors.Is(e, errNoStartupRecord) {
				return acknowledgeStartupNotice(root, c, id)
			}
			if e != nil || v.ID != id || v.ReadOnly {
				return providerconfig.ErrConflict
			}
			_, e = linkStartupRecord(root, "seen-publication-"+id+".json", id)
			return e
		})
		if err != nil {
			return operator.NoticeView{}, err
		}
	}
	// Historical holds remain readable after revocation. A stale binding
	// cannot acknowledge a newer notice or change execution state.
	root, err := privateInstallRoot(home)
	if err != nil {
		return operator.NoticeView{}, err
	}
	defer root.Close()
	if v, e := retainedNotice(ctx, root, b); !errors.Is(e, errNoStartupRecord) {
		if e != nil {
			return operator.NoticeView{}, e
		}
		snapshot, readErr := providerconfig.Load(home)
		v.ReadOnly = v.ReadOnly || readErr != nil || snapshot.Revision != b.Revision
		if id != "" && !v.ValidFor(id) {
			return operator.NoticeView{}, providerconfig.ErrConflict
		}
		return v, nil
	}
	n, err := readStartupNotice(root, c)
	if id == "" && errors.Is(err, errNoStartupRecord) {
		return operator.NoticeView{}, operator.ErrNoStartupNotice
	}
	if err != nil {
		return operator.NoticeView{}, err
	}
	snapshot, settingsErr := providerconfig.Load(home)
	return operator.NoticeView{ReadOnly: settingsErr != nil || snapshot.Revision != b.Revision, ID: n.ID, Reason: n.Hold.Reason, At: n.Hold.At, Acknowledged: n.Acknowledged}, nil
}

// Only a visible, authenticated console asks to announce a displayed item.
// A lost response may suppress its transient alert. The durable inbox item
// remains visible and unacknowledged until a separate owner action.
func claimAnnouncement(ctx context.Context, home string, b operator.NoticeBinding, id string) (operator.NoticeView, error) {
	var v operator.NoticeView
	if !b.Valid() || id == "" {
		return v, providerconfig.ErrInvalid
	}
	err := providerconfig.GuardNoticeReceipt(ctx, home, b.Revision, func(root *os.Root) error {
		current, err := lookupStartupNotice(ctx, home, b, "")
		if err != nil || current.ID != id || current.ReadOnly || ctx.Err() != nil {
			return providerconfig.ErrConflict
		}
		v = current
		if v.Acknowledged {
			return nil
		}
		key, err := contracts.Digest([]any{b, id})
		if err != nil {
			return err
		}
		name := "announced-" + key + ".json"
		created := false
		if _, e := root.Lstat(name); errors.Is(e, os.ErrNotExist) {
			created, err = linkStartupRecord(root, name, key)
			if err != nil {
				return err
			}
		}
		data, err := readReleaseFile(root, name, 0600, 128)
		if err != nil || string(data) != "\""+key+"\"\n" {
			return providerconfig.ErrInvalid
		}
		v.Announce = created
		return nil
	})
	if err != nil {
		return operator.NoticeView{}, err
	}
	return v, nil
}
