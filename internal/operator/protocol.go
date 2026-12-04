// Package operator exposes the enrollment-local owner control protocol.
package operator

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
)

const (
	endpoint       = "/v1/operate"
	repairEndpoint = "/v1/draft-repair"
	listEndpoint   = "/v1/work"
	maxWire        = 16 << 10
	// Review source carries two bounded 8 KiB text blobs and the exact
	// review input. Only this response gets the larger limit.
	maxReviewSourceWire = 48 << 10
	// A repair may keep its exact correction in both the admission and current call.
	maxRepairAdmissionWire = 48 << 10
	// The repair request carries two original 64 KiB files in base64 plus
	// the bounded manifest and correction. Only this owner route is wider.
	maxRepairRequestWire  = jsoninput.MaxDraftRepairBytes
	repairTimeout         = 32 * time.Second
	RepairDraft           = "repair-draft"
	Status                = "status"
	Cancel                = "cancel"
	Reconcile             = "reconcile"
	Clarify               = "clarify"
	Export                = "export"
	ReviewSource          = "review-source"
	ReviewSummarySource   = "review-summary-source"
	ExecutedVerification  = "executed-verification"
	UnstartedVerification = "unstarted-verification"
)

// Request targets an existing admitted child. The connection selects the
// operator and the server selects the enrollment and receipt.
type Request struct {
	SchemaVersion   int                              `json:"schema_version"`
	Operation       string                           `json:"operation"`
	RunID           string                           `json:"run_id"`
	Manifest        contracts.Manifest               `json:"manifest"`
	Review          *contracts.OperatorReview        `json:"review,omitempty"`
	Clarification   *contracts.OperatorClarification `json:"clarification,omitempty"`
	DraftRepair     *contracts.OperatorDraftRepair   `json:"draft_repair,omitempty"`
	EvidenceSHA256  string                           `json:"evidence_sha256,omitempty"`
	RetainedHandoff bool                             `json:"retained_handoff,omitempty"`
}

func (r Request) Validate() error {
	if r.SchemaVersion != contracts.Version || len(r.RunID) == 0 || len(r.RunID) > 128 || strings.IndexFunc(r.RunID, func(c rune) bool { return c < 33 || c > 126 }) >= 0 {
		return contracts.Reject(contracts.CodeInvalid, "operator request requires an exact child run")
	}
	if (r.Operation != ReviewSource && r.RetainedHandoff) ||
		(!reviewSourceOperation(r.Operation) && r.Operation != ExecutedVerification && r.Operation != UnstartedVerification && r.EvidenceSHA256 != "") {
		return contracts.Reject(contracts.CodeInvalid, "operator evidence options require the matching read operation")
	}
	if r.Operation != RepairDraft && r.DraftRepair != nil {
		return contracts.Reject(contracts.CodeInvalid, "publication proof is only accepted by repair-draft")
	}
	switch r.Operation {
	case RepairDraft:
		if !r.Manifest.DeliverCandidate || r.DraftRepair == nil || r.Review != nil || r.Clarification != nil {
			return contracts.Reject(contracts.CodeConflict, "draft repair requires its completed delivery and owner correction")
		}
		return r.DraftRepair.Validate()
	case ReviewSource, ReviewSummarySource, ExecutedVerification, UnstartedVerification:
		if !r.Manifest.DeliverCandidate || r.Review != nil || r.Clarification != nil ||
			!contracts.IsDigest(r.EvidenceSHA256) {
			return contracts.Reject(contracts.CodeInvalid, "candidate delivery requires its exact evidence digest")
		}
	case Status, Cancel, Reconcile, Export:
		if r.Review != nil || r.Clarification != nil {
			return contracts.Reject(contracts.CodeInvalid, "unexpected review on a lifecycle operation")
		}
	case Clarify:
		if !r.Manifest.RequireClarification || r.Clarification == nil || r.Review != nil {
			return contracts.Reject(contracts.CodeConflict, "clarification requires an enrolled pending candidate")
		}
		return r.Clarification.Validate()
	case contracts.DeliveryApprove, contracts.DeliveryRepair:
		if !r.Manifest.DeliverCandidate || r.Review == nil || r.Clarification != nil || r.Review.Decision.Action != r.Operation || r.Review.Decision.Run.RunID != r.RunID {
			return contracts.Reject(contracts.CodeConflict, "review operation differs from its exact delivery")
		}
		return r.Review.Validate()
	default:
		return contracts.Reject(contracts.CodeInvalid, "unsupported operator request")
	}
	return nil
}

func reviewSourceOperation(operation string) bool {
	return operation == ReviewSource || operation == ReviewSummarySource
}

type listRequest struct {
	SchemaVersion int    `json:"schema_version"`
	After         string `json:"after,omitempty"`
}

type response struct {
	SchemaVersion int                             `json:"schema_version"`
	Admission     *contracts.Admission            `json:"admission,omitempty"`
	Work          *contracts.OperatorWorkPage     `json:"work,omitempty"`
	Evidence      *contracts.EvidenceExport       `json:"evidence,omitempty"`
	ReviewSource  *contracts.OperatorReviewSource `json:"review_source,omitempty"`
	Error         *failure                        `json:"error,omitempty"`
}

type failure struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Handler receives the effective user ID returned by the socket kernel API.
// The client cannot supply this value in its request.
type Handler func(context.Context, uint32, Request) (contracts.Admission, error)

// ViewHandlers provide read-only views from the server's configured enrollment.
type ViewHandlers struct {
	List         func(context.Context, string) (contracts.OperatorWorkPage, error)
	Export       func(context.Context, Request) (contracts.EvidenceExport, error)
	ReviewSource func(context.Context, Request) (contracts.OperatorReviewSource, error)
}

type peerKey struct{}

type peer struct {
	uid   uint32
	valid bool
}

func handle(owner uint32, operation Handler, views ViewHandlers) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, _ := r.Context().Value(peerKey{}).(peer)
		if !p.valid || p.uid != owner {
			writeResponse(w, http.StatusForbidden, nil, &failure{"forbidden", "operator socket requires its owner"})
			return
		}
		limit := int64(maxWire)
		if r.RequestURI == repairEndpoint {
			limit = maxRepairRequestWire
		}
		if r.Method != http.MethodPost || (r.RequestURI != endpoint && r.RequestURI != repairEndpoint &&
			(r.RequestURI != listEndpoint || views.List == nil)) || r.Header.Get("Content-Type") != "application/json" ||
			r.Header.Get("Content-Encoding") != "" || r.ContentLength > limit {
			writeResponse(w, http.StatusBadRequest, nil, &failure{contracts.CodeInvalid, "unsupported operator request"})
			return
		}
		data, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
		if err != nil || int64(len(data)) > limit {
			writeResponse(w, http.StatusBadRequest, nil, &failure{contracts.CodeInvalid, "invalid bounded operator request"})
			return
		}
		if r.RequestURI == listEndpoint {
			ctx, stop := context.WithTimeout(r.Context(), 8*time.Second)
			defer stop()
			var view listRequest
			if jsoninput.Decode(data, &view) != nil || view.SchemaVersion != contracts.Version || !contracts.ValidOperatorCursor(view.After) {
				writeResponse(w, http.StatusBadRequest, nil, &failure{contracts.CodeInvalid, "invalid operator work request"})
				return
			}
			page, err := views.List(ctx, view.After)
			if err != nil {
				writeResponse(w, http.StatusConflict, nil, safeFailure(err))
				return
			}
			writeValue(w, http.StatusOK, response{SchemaVersion: contracts.Version, Work: &page})
			return
		}
		var request Request
		var decodeErr error
		if r.RequestURI == repairEndpoint {
			decodeErr = jsoninput.DecodeDraftRepair(data, &request, func() bool { return request.Operation == RepairDraft })
		} else {
			decodeErr = jsoninput.Decode(data, &request)
		}
		if decodeErr != nil || request.Validate() != nil ||
			(request.Operation == RepairDraft) != (r.RequestURI == repairEndpoint) {
			writeResponse(w, http.StatusBadRequest, nil, &failure{contracts.CodeInvalid, "invalid bounded operator request"})
			return
		}
		requestTimeout := 8 * time.Second
		if request.Operation == RepairDraft {
			requestTimeout = repairTimeout
			// The original history, Git bundle and external observations are all
			// read before reserving a repair. Keep their limit off other routes.
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(repairTimeout + 3*time.Second))
		}
		ctx, stop := context.WithTimeout(r.Context(), requestTimeout)
		defer stop()
		if request.Operation == Export {
			if views.Export == nil {
				writeResponse(w, http.StatusBadRequest, nil, &failure{contracts.CodeInvalid, "operator export is unavailable"})
				return
			}
			exported, err := views.Export(ctx, request)
			if err != nil {
				writeResponse(w, http.StatusConflict, nil, safeFailure(err))
				return
			}
			if !exported.CheckFor(request.Manifest, request.RunID) {
				writeResponse(w, http.StatusInternalServerError, nil, &failure{contracts.CodeEvidenceLost, "operator export identities are unavailable"})
				return
			}
			writeValue(w, http.StatusOK, response{SchemaVersion: contracts.Version, Evidence: &exported})
			return
		}
		if reviewSourceOperation(request.Operation) {
			if views.ReviewSource == nil {
				writeResponse(w, http.StatusBadRequest, nil, &failure{contracts.CodeInvalid, "operator review source is unavailable"})
				return
			}
			source, err := views.ReviewSource(ctx, request)
			if err != nil {
				writeResponse(w, http.StatusConflict, nil, safeFailure(err))
				return
			}
			if !source.CheckFor(request.Manifest, request.RunID, request.EvidenceSHA256) {
				writeResponse(w, http.StatusInternalServerError, nil, &failure{contracts.CodeEvidenceLost, "operator review source identities are unavailable"})
				return
			}
			writeValue(w, http.StatusOK, response{SchemaVersion: contracts.Version, ReviewSource: &source})
			return
		}
		value, err := operation(ctx, p.uid, request)
		if err != nil {
			writeResponse(w, http.StatusConflict, nil, safeFailure(err))
			return
		}
		writeResponse(w, http.StatusOK, &value, nil)
	})
}

func safeFailure(err error) *failure {
	var readLimit *contracts.DraftRepairReadLimitError
	if errors.As(err, &readLimit) {
		return &failure{contracts.CodeUnknown, readLimit.Error()}
	}
	var promptLimit *contracts.DraftRepairPromptLimitError
	if errors.As(err, &promptLimit) {
		return &failure{contracts.CodeInvalid, promptLimit.Error()}
	}
	var coded *contracts.Error
	if errors.As(err, &coded) {
		switch coded.Code {
		case contracts.CodeInvalid:
			return &failure{coded.Code, "request is invalid for the enrolled task"}
		case contracts.CodeConflict:
			if errors.Is(err, contracts.ErrDeliveryHandoffComplete) {
				return &failure{coded.Code, contracts.ErrDeliveryHandoffComplete.Error()}
			}
			return &failure{coded.Code, "request differs from enrolled task or child identity"}
		case contracts.CodeExpired:
			return &failure{coded.Code, "operator decision deadline has passed"}
		case contracts.CodeEvidenceLost:
			return &failure{coded.Code, "retained operator evidence is unavailable"}
		case contracts.CodeMissingLineage:
			return &failure{coded.Code, "existing task lineage is unavailable"}
		}
	}
	return &failure{contracts.CodeUnknown, "operator outcome is unconfirmed"}
}

func writeResponse(w http.ResponseWriter, status int, value *contracts.Admission, failure *failure) {
	writeValue(w, status, response{SchemaVersion: contracts.Version, Admission: value, Error: failure})
}

func writeValue(w http.ResponseWriter, status int, value response) {
	var data []byte
	var err error
	limit := maxWire
	if value.ReviewSource != nil {
		limit = maxReviewSourceWire
		var buffer bytes.Buffer
		encoder := json.NewEncoder(&buffer)
		encoder.SetEscapeHTML(false)
		err = encoder.Encode(value)
		data = buffer.Bytes()
	} else if value.Admission != nil && value.Admission.DraftRepair != nil {
		limit = maxRepairAdmissionWire
		data, err = encodeWire(value)
	} else {
		data, err = json.Marshal(value)
	}
	if err != nil || len(data) > limit {
		status = http.StatusInternalServerError
		data = []byte(`{"schema_version":1,"error":{"code":"unknown","message":"operator response is unavailable"}}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(data)
}

// Call performs one bounded operation over a direct Unix-domain connection.
func Call(ctx context.Context, socket string, action Request) (contracts.Admission, error) {
	if reviewSourceOperation(action.Operation) {
		return contracts.Admission{}, contracts.Reject(contracts.CodeInvalid, "use the review source request path")
	}
	if err := action.Validate(); err != nil {
		return contracts.Admission{}, err
	}
	digest, err := contracts.Digest(action.Manifest)
	if err != nil {
		return contracts.Admission{}, contracts.Reject(contracts.CodeInvalid, "operator task cannot be encoded")
	}
	route := endpoint
	if action.Operation == RepairDraft {
		route = repairEndpoint
	}
	result, err := exchange(ctx, socket, route, action, maxRepairAdmissionWire)
	if err != nil {
		return contracts.Admission{}, err
	}
	a := result.Admission
	if a == nil || result.Work != nil || result.Evidence != nil || result.ReviewSource != nil ||
		a.SchemaVersion != contracts.Version || a.Scope != action.Manifest.Scope ||
		a.EpochID != action.Manifest.EpochID || a.TaskID != action.Manifest.TaskID ||
		a.SubmissionID != action.Manifest.SubmissionID || a.RequestDigest != digest {
		return contracts.Admission{}, contracts.Reject(contracts.CodeUnknown, "operator response did not match the requested task")
	}
	var original *contracts.RunRef
	if a.DraftRepair != nil {
		original = &a.DraftRepair.OriginalRun
	}
	if (original == nil && a.Run.WorkflowID != action.Manifest.WorkflowID()) ||
		(original != nil && !action.Manifest.CheckChildRun(a.Run, original)) {
		return contracts.Admission{}, contracts.Reject(contracts.CodeUnknown, "operator response did not match the requested child")
	}
	if action.Operation == RepairDraft {
		expected := contracts.RunRef{WorkflowID: action.Manifest.WorkflowID(), RunID: action.RunID}
		if !action.DraftRepair.Matches(expected, a.DraftRepair) || a.DraftRepair.OwnerUID != uint32(os.Geteuid()) {
			return contracts.Admission{}, contracts.Reject(contracts.CodeUnknown, "operator response did not match the owner correction")
		}
	} else if a.Run.RunID != action.RunID {
		return contracts.Admission{}, contracts.Reject(contracts.CodeUnknown, "operator response did not match the requested child")
	}
	return *a, nil
}

// CallVerificationRejection confirms a rejected stage against the selected
// retained verifier receipt or unstarted fence.
func CallVerificationRejection(ctx context.Context, socket string, request Request) (contracts.Admission, error) {
	if request.Operation != ExecutedVerification && request.Operation != UnstartedVerification {
		return contracts.Admission{}, contracts.Reject(contracts.CodeInvalid, "expected an exact verification rejection read")
	}
	admission, err := Call(ctx, socket, request)
	if err != nil {
		return contracts.Admission{}, err
	}
	return admission, admission.CheckVerificationRejection(request.EvidenceSHA256)
}

// List returns one bounded, enrollment-local page without selecting a run.
func List(ctx context.Context, socket, after string) (contracts.OperatorWorkPage, error) {
	if !contracts.ValidOperatorCursor(after) {
		return contracts.OperatorWorkPage{}, contracts.Reject(contracts.CodeInvalid, "invalid operator page cursor")
	}
	result, err := exchange(ctx, socket, listEndpoint, listRequest{SchemaVersion: contracts.Version, After: after}, maxWire)
	if err != nil {
		return contracts.OperatorWorkPage{}, err
	}
	if result.Admission != nil || result.Evidence != nil || result.ReviewSource != nil || result.Work == nil || !result.Work.CheckCursor(after) {
		return contracts.OperatorWorkPage{}, contracts.Reject(contracts.CodeUnknown, "invalid operator work page")
	}
	return *result.Work, nil
}

// CallExport reads a checked, redacted evidence summary of one exact child.
func CallExport(ctx context.Context, socket string, action Request) (contracts.EvidenceExport, error) {
	if action.Operation != Export {
		return contracts.EvidenceExport{}, contracts.Reject(contracts.CodeInvalid, "operator request is not an export")
	}
	if err := action.Validate(); err != nil {
		return contracts.EvidenceExport{}, err
	}
	result, err := exchange(ctx, socket, endpoint, action, maxWire)
	if err != nil {
		return contracts.EvidenceExport{}, err
	}
	if result.Admission != nil || result.Work != nil || result.ReviewSource != nil || result.Evidence == nil || !result.Evidence.CheckFor(action.Manifest, action.RunID) {
		return contracts.EvidenceExport{}, contracts.Reject(contracts.CodeUnknown, "operator export did not match the requested child")
	}
	return *result.Evidence, nil
}

// CallReviewSource reads two bounded blobs from one exact owner review.
func CallReviewSource(ctx context.Context, socket string, action Request) (contracts.OperatorReviewSource, error) {
	if !reviewSourceOperation(action.Operation) {
		return contracts.OperatorReviewSource{}, contracts.Reject(contracts.CodeInvalid, "operator request is not a source review")
	}
	if err := action.Validate(); err != nil {
		return contracts.OperatorReviewSource{}, err
	}
	result, err := exchange(ctx, socket, endpoint, action, maxReviewSourceWire)
	if err != nil {
		return contracts.OperatorReviewSource{}, err
	}
	source := result.ReviewSource
	if result.Admission != nil || result.Work != nil || result.Evidence != nil || source == nil ||
		!source.CheckFor(action.Manifest, action.RunID, action.EvidenceSHA256) ||
		(action.Operation == ReviewSource && (source.RepairEvidenceReady != nil || source.VerifierEvidenceReady != nil ||
			source.ClarificationEvidenceReady != nil || source.ReviewStateChanged || source.CurrentReviewState != "")) {
		return contracts.OperatorReviewSource{}, contracts.Reject(contracts.CodeUnknown, "operator review source did not match the requested child")
	}
	return *source, nil
}

func exchange(ctx context.Context, socket, route string, action any, responseLimit int64) (response, error) {
	if !filepath.IsAbs(socket) {
		return response{}, contracts.Reject(contracts.CodeInvalid, "operator socket path must be absolute")
	}
	requestLimit := maxWire
	if route == repairEndpoint {
		requestLimit = maxRepairRequestWire
	}
	data, err := encodeWire(action)
	if err != nil || len(data) > requestLimit {
		return response{}, contracts.Reject(contracts.CodeInvalid, "operator request exceeds its wire limit")
	}
	transport := &http.Transport{DisableKeepAlives: true, MaxResponseHeaderBytes: 4096,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			conn, err := (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "unix", socket)
			if err != nil {
				return nil, err
			}
			p := identify(conn)
			if !p.valid || p.uid != uint32(os.Geteuid()) {
				_ = conn.Close()
				return nil, errors.New("operator socket is outside the effective user")
			}
			return conn, nil
		}}
	defer transport.CloseIdleConnections()
	requestTimeout := 12 * time.Second
	if route == repairEndpoint {
		requestTimeout = repairTimeout + 4*time.Second
	}
	client := http.Client{Transport: transport, Timeout: requestTimeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://operator"+route, bytes.NewReader(data))
	if err != nil {
		return response{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	out, err := client.Do(req)
	if err != nil {
		return response{}, contracts.Reject(contracts.CodeUnknown, "cannot reach operator socket")
	}
	defer out.Body.Close()
	var result response
	body, err := io.ReadAll(io.LimitReader(out.Body, responseLimit+1))
	if err != nil || int64(len(body)) > responseLimit || jsoninput.Decode(body, &result) != nil || result.SchemaVersion != contracts.Version {
		return response{}, contracts.Reject(contracts.CodeUnknown, "invalid operator response")
	}
	if out.StatusCode != http.StatusOK && result.Admission == nil && result.Work == nil && result.Evidence == nil && result.ReviewSource == nil && result.Error != nil {
		return response{}, contracts.Reject(result.Error.Code, result.Error.Message)
	}
	if out.StatusCode != http.StatusOK || result.Error != nil {
		return response{}, contracts.Reject(contracts.CodeUnknown, "invalid operator response")
	}
	return result, nil
}

func encodeWire(value any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}
