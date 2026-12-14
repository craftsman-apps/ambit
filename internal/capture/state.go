package capture

import (
	"encoding/json"
	"sort"
	"time"
)

// StateConfigMap is the ConfigMap in which the controller says which windows are in the gateway's tracing filter and why the others are
// not. The controller writes it; the console reads it to tell an admin that a window is Active but not capturing. It holds window names
// and plain reasons only: never a person or a text of a call (a reason may name Models).
const StateConfigMap = "ambit-capture-state"

// StateKey is the key of the JSON in StateConfigMap.
const StateKey = "state"

// State is what the controller published about the windows that are in force (Active, started and not ended).
type State struct {
	// At is when the controller wrote this state.
	At time.Time `json:"at"`
	// Capturing lists the windows that are in the filter the gateway runs.
	Capturing []string `json:"capturing"`
	// NotCapturing maps the name of a window in force that is not in the filter to the reason, a plain sentence.
	NotCapturing map[string]string `json:"notCapturing"`
	// Attach is the check of the TLS policy of ambit-capture while a window waits for it: the controller keeps it here so that a restart does
	// not start the 30 seconds again. Nil when no check is running. The console does not read it.
	Attach *AttachCheck `json:"attach,omitempty"`
}

// AttachCheck is the check of one generation of the policy ambit-capture-tls: agentgateway has a time to attach it after the probe block is
// written, and a failed check holds the block back until RetryAt.
type AttachCheck struct {
	Generation int64     `json:"generation"`
	Since      time.Time `json:"since,omitzero"`     // when the probe block was written for this check
	Failures   int       `json:"failures,omitempty"` // checks in a row that ended without Attached
	RetryAt    time.Time `json:"retryAt,omitzero"`   // until then the block is held back
}

// Encode is the JSON of the state with its names in order, so an unchanged state is the same text.
func (s State) Encode() (string, error) {
	c := append([]string{}, s.Capturing...)
	sort.Strings(c)
	n := s.NotCapturing
	if n == nil {
		n = map[string]string{}
	}
	var a *AttachCheck
	if s.Attach != nil {
		a = &AttachCheck{Generation: s.Attach.Generation, Failures: s.Attach.Failures}
		if !s.Attach.Since.IsZero() {
			a.Since = s.Attach.Since.UTC().Truncate(time.Second)
		}
		if !s.Attach.RetryAt.IsZero() {
			a.RetryAt = s.Attach.RetryAt.UTC().Truncate(time.Second)
		}
	}
	b, err := json.Marshal(State{At: s.At.UTC().Truncate(time.Second), Capturing: c, NotCapturing: n, Attach: a})
	return string(b), err
}

// DecodeState reads the JSON of StateKey.
func DecodeState(text string) (State, error) {
	var s State
	err := json.Unmarshal([]byte(text), &s)
	return s, err
}
