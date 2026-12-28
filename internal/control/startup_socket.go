package control

import (
	"context"
	"net"
	"os"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/operator"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
)

// ServeStartupNotice accepts one already-connected stream from the separate
// service listener. The service supplies its installation pin and enrolled
// identities. Neither the client nor a startup notice selects the store.
func ServeStartupNotice(ctx context.Context, conn *net.UnixConn, b operator.NoticeBinding) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return b.ServeNotice(conn, func(id string) (operator.NoticeView, error) {
		return lookupStartupNotice(ctx, reviewHome, b, id)
	})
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
	if err != nil {
		return operator.NoticeView{}, err
	}
	return operator.NoticeView{ID: n.ID, Reason: n.Hold.Reason, At: n.Hold.At, Acknowledged: n.Acknowledged}, nil
}
