package github

// GitPushObservation describes only the local command and its acknowledgement.
// The repository and branch must be observed separately after any attempt.
type GitPushObservation struct {
	State          string `json:"state"`
	Reason         string `json:"reason"`
	ProcessStarted bool   `json:"process_started"`
}
