package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Capture window states. There is no Pending and no Denied state: an admin alone starts a window and it is Active at once.
const (
	CaptureActive  = "Active"
	CaptureEnded   = "Ended"   // the end time passed
	CaptureStopped = "Stopped" // an admin, the byte limit, an offboarded admin or "capture disabled" stopped it
	CaptureDeleted = "Deleted" // the keys are destroyed and the rows are deleted (the proof records say when)
)

// CaptureWindowSpec is a time-limited window in which the content of some calls is kept (masked and sealed). Only the
// Ambit console writes it. It cannot be changed: a changed scope or time is a new window.
//
// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="a capture window cannot be changed; start a new one"
// +kubebuilder:validation:XValidation:rule="timestamp(self.end) > timestamp(self.start)",message="end must be after start"
type CaptureWindowSpec struct {
	// Scope says whose calls are captured: exactly one list.
	Scope CaptureScope `json:"scope"`
	// Start of the window. The window is [start, end) on the start time of each call: a call that starts inside the
	// window is captured even when it ends after end.
	Start metav1.Time `json:"start"`
	// End of the window (at most capture.maxWindow after start). The gateway checks it for every call, so capture stops
	// at this time even when the console or the controller is slow.
	End metav1.Time `json:"end"`
	// Retention is how long the content of each call is kept after the call (at most capture.maxRetention).
	// +kubebuilder:validation:XValidation:rule="duration(self) > duration('0s')",message="retention must be above 0"
	Retention metav1.Duration `json:"retention"`
	// Reason is the case or the cause. It is part of the audit record.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=200
	Reason string `json:"reason"`
	// StartedBy is the admin who started the window, set by the console from the sign-in. A window without it captures
	// nothing.
	// +kubebuilder:validation:MaxLength=320
	// +optional
	StartedBy string `json:"startedBy,omitempty"`
}

// CaptureScope has exactly one list. Values may not contain a double quote, a backslash, a control character,
// a parenthesis or a vertical bar: they are written into the gateway's filter expression.
//
// A person scope and a group scope include the calls of the person's agents (an agent key carries its owner's email and
// groups). An agent scope is only that agent's calls. A server scope is the tool calls of every caller on that server.
// A model scope matches the model that served the call (after a fallback), not the name the client sent: to capture
// everything sent to a model, list the model and its fallback targets.
//
// +kubebuilder:validation:XValidation:rule="(has(self.people) ? 1 : 0) + (has(self.groups) ? 1 : 0) + (has(self.agents) ? 1 : 0) + (has(self.servers) ? 1 : 0) + (has(self.models) ? 1 : 0) == 1",message="give exactly one of people, groups, agents, servers or models"
type CaptureScope struct {
	// People are email addresses.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=20
	// +kubebuilder:validation:items:Pattern=`^[^"\\|()\x00-\x1f\x7f\s]{1,200}$`
	// +listType=set
	// +optional
	People []string `json:"people,omitempty"`
	// Groups are group names as the identity provider sends them.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=20
	// +kubebuilder:validation:items:Pattern=`^[^"\\|()\x00-\x1f\x7f]{1,200}$`
	// +listType=set
	// +optional
	Groups []string `json:"groups,omitempty"`
	// Agents are agent IDs.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=20
	// +kubebuilder:validation:items:Pattern=`^[A-Za-z0-9][A-Za-z0-9._:-]{0,199}$`
	// +listType=set
	// +optional
	Agents []string `json:"agents,omitempty"`
	// Servers are Server names.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=20
	// +kubebuilder:validation:items:Pattern=`^[a-z0-9]([-a-z0-9.]{0,251}[a-z0-9])?$`
	// +listType=set
	// +optional
	Servers []string `json:"servers,omitempty"`
	// Models are Model names (object names). A window follows the name that clients send (spec.model of the Model), so a Model whose name has a wildcard, or whose name another Model also serves, is refused when the window starts unless every Model with that name is listed.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=20
	// +kubebuilder:validation:items:Pattern=`^[a-z0-9]([-a-z0-9.]{0,251}[a-z0-9])?$`
	// +listType=set
	// +optional
	Models []string `json:"models,omitempty"`
}

// CaptureStop says who or what stopped a window.
type CaptureStop struct {
	// By is the admin's email, or "ambit-console" for an automatic stop.
	// +optional
	By string `json:"by,omitempty"`
	// At is the time of the stop.
	// +optional
	At *metav1.Time `json:"at,omitempty"`
	// Why is the reason, for example "capture disabled", "byte limit reached" or "admin offboarded".
	// +kubebuilder:validation:MaxLength=200
	// +optional
	Why string `json:"why,omitempty"`
}

// CaptureCounts are the counters of a window (written by the console from the capture store).
type CaptureCounts struct {
	// +optional
	Calls int64 `json:"calls,omitempty"`
	// +optional
	Bytes int64 `json:"bytes,omitempty"`
	// +optional
	People int64 `json:"people,omitempty"`
	// +optional
	Views int64 `json:"views,omitempty"`
	// +optional
	Downloads int64 `json:"downloads,omitempty"`
}

// CaptureWindowStatus is written only by the console.
type CaptureWindowStatus struct {
	// State is Active, Ended, Stopped or Deleted.
	// +kubebuilder:validation:Enum=Active;Ended;Stopped;Deleted
	// +optional
	State string `json:"state,omitempty"`
	// +optional
	Stopped CaptureStop `json:"stopped,omitempty"`
	// +optional
	Captured CaptureCounts `json:"captured,omitempty"`
	// KeysDestroyedAt is the time the window's keys were destroyed.
	// +optional
	KeysDestroyedAt *metav1.Time `json:"keysDestroyedAt,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="State",type=string,JSONPath=`.status.state`
// +kubebuilder:printcolumn:name="Start",type=string,JSONPath=`.spec.start`
// +kubebuilder:printcolumn:name="End",type=string,JSONPath=`.spec.end`

// CaptureWindow keeps the content of some calls for a short time. Only the Ambit console writes it; the CRD is always
// installed and does nothing unless capture.enabled is true.
type CaptureWindow struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              CaptureWindowSpec   `json:"spec"`
	Status            CaptureWindowStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
type CaptureWindowList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []CaptureWindow `json:"items"`
}

func init() {
	SchemeBuilder.Register(&CaptureWindow{}, &CaptureWindowList{})
}
