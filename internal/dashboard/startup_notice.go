package dashboard

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/operator"
)

// StartupNoticeSource binds notice readback and acknowledgment to one enrolled revision.
type StartupNoticeSource struct {
	Binding operator.NoticeBinding
	Control func(context.Context, operator.RunCommand) (operator.RunView, error)
	Lookup  func(ctx context.Context, id string) (operator.NoticeView, error)
}

type startupNoticeKey struct {
	ID         string `json:"id"`
	Repository string `json:"repository"`
	Revision   string `json:"revision"`
}

type startupNoticeReply struct {
	startupNoticeKey
	Reason       string    `json:"reason"`
	At           time.Time `json:"at"`
	Acknowledged bool      `json:"acknowledged"`
	ReadOnly     bool      `json:"read_only"`
}

func sendStartupNotice(w http.ResponseWriter, notice *startupNoticeReply) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(struct {
		Notice *startupNoticeReply `json:"notice"`
	}{Notice: notice})
}

func (s StartupNoticeSource) serve(w http.ResponseWriter, r *http.Request, host string) {
	if r.URL.RawQuery != "" || r.URL.ForceQuery || (r.Method == http.MethodGet && r.Body != nil && r.Body != http.NoBody) {
		http.Error(w, "Invalid startup notice request.", http.StatusBadRequest)
		return
	}
	var id string
	if r.Method == http.MethodPost {
		if s.Lookup == nil || !s.Binding.Valid() || len(r.Header.Values("Origin")) != 1 || r.Header.Get("Origin") != "http://"+host {
			http.Error(w, "This session cannot acknowledge a startup notice.", http.StatusForbidden)
			return
		}
		var ok bool
		id, ok = s.readAcknowledgment(w, r)
		if !ok {
			return
		}
	}
	if s.Lookup == nil {
		sendStartupNotice(w, nil)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	view, err := s.Lookup(ctx, id)
	if errors.Is(err, operator.ErrNoStartupNotice) && id == "" {
		sendStartupNotice(w, nil)
		return
	}
	if err != nil || ctx.Err() != nil || !view.ValidFor(id) {
		http.Error(w, "Startup notice unavailable. Refresh before trying again.", http.StatusServiceUnavailable)
		return
	}
	sendStartupNotice(w, &startupNoticeReply{
		startupNoticeKey: startupNoticeKey{ID: view.ID, Repository: s.Binding.Scope.RepositoryID, Revision: s.Binding.Revision},
		Reason:           view.Reason,
		At:               view.At,
		ReadOnly:         view.ReadOnly, Acknowledged: view.Acknowledged,
	})
}

func (s StartupNoticeSource) readAcknowledgment(w http.ResponseWriter, r *http.Request) (string, bool) {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" || len(r.Header.Values("Content-Type")) != 1 {
		http.Error(w, "Startup notice acknowledgment requires JSON.", http.StatusUnsupportedMediaType)
		return "", false
	}
	control := http.NewResponseController(w)
	if err := control.SetReadDeadline(time.Now().Add(settingsBodyTimeout)); err != nil && !errors.Is(err, http.ErrNotSupported) {
		http.Error(w, "Startup notice acknowledgment could not be read.", http.StatusInternalServerError)
		return "", false
	}
	const maxRequest = 1024
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequest))
	if err == nil {
		if err := control.SetReadDeadline(time.Time{}); err != nil && !errors.Is(err, http.ErrNotSupported) {
			http.Error(w, "Startup notice acknowledgment could not be read.", http.StatusInternalServerError)
			return "", false
		}
	}
	var key startupNoticeKey
	if err != nil || jsoninput.DecodeBounded(body, &key, maxRequest) != nil || !contracts.IsDigest(key.ID) || !contracts.IsDigest(key.Revision) {
		http.Error(w, "Invalid startup notice acknowledgment.", http.StatusBadRequest)
		return "", false
	}
	if key.Repository != s.Binding.Scope.RepositoryID || key.Revision != s.Binding.Revision {
		http.Error(w, "Startup notice changed. Refresh before trying again.", http.StatusConflict)
		return "", false
	}
	return key.ID, true
}
