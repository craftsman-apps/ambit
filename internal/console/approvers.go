package console

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	approversConfigMap = "ambit-console-approvers" // no ambitproject.dev/key* label, like ambit-console-groups
	approverWindow     = 90 * 24 * time.Hour       // someone not seen for this long is no longer counted as an approver
)

// ApproverStore remembers who signed in as an approver or an admin (email, role, time), so the request form can say when
// nobody else could decide on a request. Ambit has no user directory: the role comes from the sign-in groups.
type ApproverStore struct {
	Client    client.Client
	Namespace string
	Now       func() time.Time // tests; nil is time.Now
}

// KnownApprover is a person who signed in as an approver or admin within approverWindow.
type KnownApprover struct {
	Email    string    `json:"email"`
	Role     string    `json:"role"`
	LastSeen time.Time `json:"lastSeen"`
}

func (a *ApproverStore) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

func parseApprovers(raw string) []KnownApprover {
	var out []KnownApprover
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			slog.Warn("ambit-console-approvers is not valid JSON; starting over", "err", err)
		}
	}
	return out
}

// RecordAsync records a sign-in in the background; sign-in never waits for it. A viewer is not listed, and a person who
// signs in as a viewer after being an approver is dropped from the list.
func (a *ApproverStore) RecordAsync(ctx context.Context, s Session) {
	if s.Email == "" {
		return
	}
	ctx = context.WithoutCancel(ctx)
	go func() {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if err := a.Record(ctx, s.Email, s.Role); err != nil {
			slog.Error("record sign-in of an approver", "err", err)
		}
	}()
}

// Record notes that email signed in now with role (a viewer is removed from the list instead), and drops people not seen
// within approverWindow. It retries an update conflict up to 3 times.
func (a *ApproverStore) Record(ctx context.Context, email, role string) error {
	var err error
	for range 3 {
		if err = a.recordOnce(ctx, strings.ToLower(email), role); !apierrors.IsConflict(err) && !apierrors.IsAlreadyExists(err) {
			return err
		}
	}
	return err
}

func (a *ApproverStore) recordOnce(ctx context.Context, email, role string) error {
	key := client.ObjectKey{Namespace: a.Namespace, Name: approversConfigMap}
	var cm corev1.ConfigMap
	create := false
	if err := a.Client.Get(ctx, key, &cm); apierrors.IsNotFound(err) {
		cm = corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace}}
		create = true
	} else if err != nil {
		return err
	}
	now := a.now().UTC()
	old := parseApprovers(cm.Data["approvers"])
	known := slices.DeleteFunc(slices.Clone(old), func(k KnownApprover) bool {
		return k.Email == email || now.Sub(k.LastSeen) > approverWindow
	})
	if role == RoleViewer {
		if create || len(known) == len(old) { // nothing to remove: no write for every viewer's sign-in
			return nil
		}
	} else {
		known = append(known, KnownApprover{Email: email, Role: role, LastSeen: now})
	}
	raw, _ := json.Marshal(known)
	cm.Data = map[string]string{"approvers": string(raw)}
	if create {
		return a.Client.Create(ctx, &cm)
	}
	return a.Client.Update(ctx, &cm)
}

// Others returns the recorded approvers and admins other than email, seen within approverWindow, sorted by email.
func (a *ApproverStore) Others(ctx context.Context, email string) ([]KnownApprover, error) {
	var cm corev1.ConfigMap
	if err := a.Client.Get(ctx, client.ObjectKey{Namespace: a.Namespace, Name: approversConfigMap}, &cm); err != nil && !apierrors.IsNotFound(err) {
		return nil, err
	}
	now := a.now()
	out := []KnownApprover{}
	for _, k := range parseApprovers(cm.Data["approvers"]) {
		if k.Email != strings.ToLower(email) && now.Sub(k.LastSeen) <= approverWindow {
			out = append(out, k)
		}
	}
	slices.SortFunc(out, func(x, y KnownApprover) int { return strings.Compare(x.Email, y.Email) })
	return out, nil
}

// ApproverView is a person who could decide on a request. The sign-in time stays inside the store: everyone signed in may
// read this list, and it does not need to say when an admin was last active.
type ApproverView struct {
	Email string `json:"email"`
	Role  string `json:"role"`
}

// ApproversView answers GET /api/server-requests/approvers. An empty list means nobody else is known to be able to decide on
// the caller's request: the form warns, and an admin can add the server directly.
type ApproversView struct {
	Approvers []ApproverView `json:"approvers"`
}

func (c *Catalog) listApprovers(w http.ResponseWriter, r *http.Request, s Session) {
	out := []ApproverView{}
	if c.Approvers != nil {
		others, err := c.Approvers.Others(r.Context(), s.Email)
		if err != nil {
			serverErr(w, err)
			return
		}
		for _, k := range others {
			out = append(out, ApproverView{Email: k.Email, Role: k.Role})
		}
	}
	writeJSON(w, http.StatusOK, ApproversView{Approvers: out})
}
