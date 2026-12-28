package control

import (
	"context"
	"errors"
	"os"
	"path/filepath"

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
	return endpoint.Listen(ctx, func(request context.Context, id string) (operator.NoticeView, error) {
		if err := checkNoticeController(reviewHome, b); err != nil {
			return operator.NoticeView{}, err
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
			return acknowledgeStartupNotice(root, c, id)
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
