package dashboard

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/operator"
)

func (s StartupNoticeSource) serveRunControl(w http.ResponseWriter, r *http.Request, host string) {
	if r.URL.RawQuery != "" || r.URL.ForceQuery || r.Method == http.MethodGet && r.Body != nil && r.Body != http.NoBody {
		http.Error(w, "Invalid run control request.", 400)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	var q operator.RunCommand
	q.Sequence = -1
	if r.Method == http.MethodPost {
		if s.Control == nil || !s.Binding.Valid() || len(r.Header.Values("Origin")) != 1 || r.Header.Get("Origin") != "http://"+host {
			http.Error(w, "This session cannot control a run.", 403)
			return
		}
		media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || media != "application/json" || len(r.Header.Values("Content-Type")) != 1 {
			http.Error(w, "Expected JSON.", 415)
			return
		}
		control := http.NewResponseController(w)
		if err := control.SetReadDeadline(time.Now().Add(settingsBodyTimeout)); err != nil && !errors.Is(err, http.ErrNotSupported) {
			http.Error(w, "Request unavailable.", 500)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1024))
		if err == nil {
			if e := control.SetReadDeadline(time.Time{}); e != nil && !errors.Is(e, http.ErrNotSupported) {
				http.Error(w, "Request unavailable.", 500)
				return
			}
		}
		if err != nil || jsoninput.DecodeBounded(body, &q, 1024) != nil || !q.Valid() || q.Action == "" {
			http.Error(w, "Invalid decision.", 400)
			return
		}
	}
	if r.Method == http.MethodGet {
		q = operator.RunCommand{}
	}
	if s.Control == nil {
		_ = json.NewEncoder(w).Encode(nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	v, err := s.Control(ctx, q)
	if err != nil || ctx.Err() != nil || !v.ValidFor(s.Binding, q) {
		http.Error(w, "Run unavailable. Refresh before acting.", 503)
		return
	}
	_ = json.NewEncoder(w).Encode(v)
}
