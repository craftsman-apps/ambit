package capture

import (
	"encoding/json"
	"sort"
	"time"
)

// StateConfigMap is the ConfigMap in which the controller says which windows are in the gateway's tracing filter and why the others are
// not. The controller writes it; the console reads it to tell an admin that a window is Active but not capturing. It holds window names
// and plain reasons only: never a person, a scope or a text of a call.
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
}

// Encode is the JSON of the state with its names in order, so an unchanged state is the same text.
func (s State) Encode() (string, error) {
	c := append([]string{}, s.Capturing...)
	sort.Strings(c)
	n := s.NotCapturing
	if n == nil {
		n = map[string]string{}
	}
	b, err := json.Marshal(State{At: s.At.UTC().Truncate(time.Second), Capturing: c, NotCapturing: n})
	return string(b), err
}

// DecodeState reads the JSON of StateKey.
func DecodeState(text string) (State, error) {
	var s State
	err := json.Unmarshal([]byte(text), &s)
	return s, err
}
