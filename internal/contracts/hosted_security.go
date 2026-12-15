package contracts

import "time"

// HostedSecurity is a redacted observation. Only live GitHub readback
// can substantiate it. A summary alone has no disposition authority.
type HostedSecurity struct {
	HistoryDigest string                 `json:"history_sha256,omitempty"`
	Repository    PublicGitHubRepository `json:"repository"`
	Pull          ReviewPullIdentity     `json:"pull"`
	AppID         uint64                 `json:"app_id,string"`
	BotID         uint64                 `json:"bot_id,string"`
	Summary       string                 `json:"summary_url"`
	Receipt       string                 `json:"receipt_url"`
	SummaryDigest string                 `json:"summary_sha256"`
	ReceiptDigest string                 `json:"receipt_sha256"`
	CompletedAt   time.Time              `json:"completed_at"`
	ReceiptAt     time.Time              `json:"receipt_at"`
	Outcome       string                 `json:"outcome"`
}
