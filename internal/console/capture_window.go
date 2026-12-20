package console

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/capture"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"
)

// CaptureSettings is capture.* of the chart.
type CaptureSettings struct {
	Enabled                            bool
	Retention, MaxRetention, MaxWindow time.Duration
	MaxActive                          int
	// MaxBytes is capture.maxBytesPerWindow: a window stops when it holds this much (sealed content, in bytes).
	MaxBytes int64
	// MaxItemBytes is capture.maxItemBytes (1Ki to 8Mi): the gateway cuts each text here. 0 means the default of 256Ki.
	MaxItemBytes int64
}

// maxItemKB is the size at which a text is cut, in KB, for the start form.
func (s CaptureSettings) maxItemKB() float64 {
	if s.MaxItemBytes <= 0 {
		return 256
	}
	return math.Round(float64(s.MaxItemBytes)/1024*100) / 100 // 1536 bytes are 1.5 KB
}

// CaptureWindows starts, stops and ends capture windows. The console is the only writer of a CaptureWindow and of its status
// (the admission policy ambit-capture-writer enforces it): the controller and ambit-capture only read. One console replica runs
// (the Deployment has maxSurge 0), so no lease is needed; every step below is safe to repeat.
type CaptureWindows struct {
	Client    client.Client
	Namespace string
	Settings  CaptureSettings
	// Keys makes the key of each window before the window is Active (nil: no key is made; tests of the window logic only).
	Keys *CaptureKeys
	// Record writes the audit record of a start. It is called when the window has its name and every check has passed, before anything is
	// created: an error stops the start, so no window and no key exist without a record (nil: no record; tests of the window logic only).
	Record func(ctx context.Context, w *v1.CaptureWindow) error
	// Now is the clock (nil: time.Now).
	Now func() time.Time

	startMu  sync.Mutex // one start at a time: the count and the filter length are checked against the windows as they are now
	wakeOnce sync.Once
	wake     chan struct{}
	// offboardedLast is the last readable offboarded/held list (Sweep goroutine only): an unreadable list stops the windows
	// of every admin named in it (L-7), rather than stopping none.
	offboardedLast []string
}

// CaptureInputError is a mistake in what an admin asked for; Error is a plain sentence to show them.
type CaptureInputError struct{ Msg string }

func (e *CaptureInputError) Error() string { return e.Msg }

func inputErr(format string, a ...any) error {
	return &CaptureInputError{Msg: fmt.Sprintf(format, a...)}
}

// StartRequest is what an admin gives to start a window.
type StartRequest struct {
	Scope v1.CaptureScope
	// Start is the first moment captured (a start in the past is a start now); End is the first moment not captured.
	Start, End time.Time
	// Retention is zero for the default capture.retention.
	Retention time.Duration
	Reason    string
	// Admin is the email of the signed-in admin (startedBy).
	Admin string
}

func (c *CaptureWindows) now() time.Time {
	if c.Now != nil {
		return c.Now().UTC().Truncate(time.Second)
	}
	return time.Now().UTC().Truncate(time.Second)
}

func (c *CaptureWindows) wakeCh() chan struct{} {
	c.wakeOnce.Do(func() { c.wake = make(chan struct{}, 1) })
	return c.wake
}

func (c *CaptureWindows) poke() {
	select {
	case c.wakeCh() <- struct{}{}:
	default:
	}
}

// Windows lists every window of the namespace.
func (c *CaptureWindows) Windows(ctx context.Context) ([]v1.CaptureWindow, error) {
	var l v1.CaptureWindowList
	if err := c.Client.List(ctx, &l, client.InNamespace(c.Namespace)); err != nil {
		return nil, err
	}
	return l.Items, nil
}

// Start checks the request and stores an Active window. Every refusal is a *CaptureInputError with its reason, or an error of the
// cluster. The caller has checked that the signed-in person is an admin who signed in again just now.
func (c *CaptureWindows) Start(ctx context.Context, req StartRequest) (*v1.CaptureWindow, error) {
	c.startMu.Lock()
	defer c.startMu.Unlock()
	s := c.Settings
	if !s.Enabled {
		return nil, inputErr("Capture is turned off. An administrator of the cluster can turn it on with capture.enabled in the Helm values.")
	}
	now := c.now()
	if req.Admin == "" {
		return nil, inputErr("The window has no admin who started it.")
	}
	if reason := strings.TrimSpace(req.Reason); reason == "" || len([]rune(req.Reason)) > 200 {
		return nil, inputErr("Give a reason or a case number, at most 200 characters.")
	}
	n, err := scopeSize(req.Scope)
	if err != nil {
		return nil, err
	}
	if n < 1 || n > 20 {
		return nil, inputErr("A window has 1 to 20 values; this one has %d.", n)
	}
	start := req.Start.UTC().Truncate(time.Second)
	if start.Before(now) {
		start = now
	}
	end := req.End.UTC().Truncate(time.Second)
	switch {
	case !end.After(start):
		return nil, inputErr("The end must be after the start.")
	case end.Sub(start) > s.MaxWindow:
		return nil, inputErr("A window may last at most %s (capture.maxWindow); this one lasts %s.", s.MaxWindow, end.Sub(start))
	}
	retention := req.Retention
	if retention == 0 {
		retention = s.Retention
	}
	if retention < time.Hour || retention > s.MaxRetention {
		return nil, inputErr("The retention must be from 1h to %s (capture.maxRetention); this one is %s.", s.MaxRetention, retention)
	}
	all, err := c.Windows(ctx)
	if err != nil {
		return nil, err
	}
	var live []v1.CaptureWindow
	for i := range all {
		if capture.Live(&all[i], now) {
			live = append(live, all[i])
		}
	}
	if len(live) >= s.MaxActive {
		return nil, inputErr("%d windows are active, and the most is %d (capture.maxActiveWindows). Stop one first, or wait for one to end.", len(live), s.MaxActive)
	}
	w := v1.CaptureWindow{ObjectMeta: metav1.ObjectMeta{Name: "cw-" + randomName(), Namespace: c.Namespace},
		Spec: v1.CaptureWindowSpec{Scope: req.Scope, Start: metav1.NewTime(start), End: metav1.NewTime(end), Retention: metav1.Duration{Duration: retention},
			Reason: strings.TrimSpace(req.Reason), StartedBy: strings.ToLower(strings.TrimSpace(req.Admin))}}
	id, wire, err := c.identityAndModels(ctx)
	if err != nil {
		return nil, err
	}
	if why := capture.ModelScopeProblem(req.Scope.Models, wire); why != "" {
		return nil, inputErr("%s", why)
	}
	if err := capture.Fits(live, w, id, wire, s.MaxActive); err != nil {
		return nil, inputErr("The gateway cannot take this window together with the active ones: %s. Use fewer values, or wait for a window to end.", strings.TrimPrefix(err.Error(), capture.ErrNotIncluded.Error()+": "))
	}
	if c.Record != nil {
		if err := c.Record(ctx, &w); err != nil {
			return nil, err
		}
	}
	// A failure after this point leaves no window and no key: both are removed (the sweep stops a window that stays without a state).
	undo := func() {
		ctx := context.WithoutCancel(ctx)
		if c.Keys != nil {
			if err := c.Keys.Destroy(ctx, w.Name); err != nil {
				slog.Warn("capture: the key of a window that did not start could not be removed", "window", w.Name, "err", err)
			}
		}
		if err := c.Client.Delete(ctx, &w); err != nil && !apierrors.IsNotFound(err) {
			slog.Warn("capture: a window that did not start could not be removed (it is stopped within a minute)", "window", w.Name, "err", err)
		}
	}
	if err := c.Client.Create(ctx, &w); err != nil {
		if apierrors.IsInvalid(err) {
			return nil, inputErr("The cluster refused the window: %s", err.Error())
		}
		return nil, err
	}
	if c.Keys != nil { // before Active: the controller and the receiver never see a window that has no key
		if err := c.Keys.Provision(ctx, w.Name); err != nil {
			undo()
			return nil, fmt.Errorf("the key of window %s could not be made, so the window was not started: %w", w.Name, err)
		}
	}
	w.Status.State = v1.CaptureActive
	if err := c.Client.Status().Update(ctx, &w); err != nil {
		undo()
		return nil, fmt.Errorf("the window %s could not be made active, so it was not started: %w", w.Name, err)
	}
	c.poke()
	return &w, nil
}

func scopeSize(s v1.CaptureScope) (int, error) {
	lists := 0
	size := 0
	for _, l := range [][]string{s.People, s.Groups, s.Agents, s.Servers, s.Models} {
		if len(l) > 0 {
			lists++
			size = len(l)
		}
	}
	if lists != 1 {
		return 0, inputErr("A window has exactly one kind of scope: people, groups, agents, servers or models.")
	}
	return size, nil
}

func randomName() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b))
}

// identityAndModels reads what the gateway's filter needs: the access-log policy's own identity expressions (from the chart's base
// ConfigMap, as the controller reads them) and the name each Model's clients send.
func (c *CaptureWindows) identityAndModels(ctx context.Context) (capture.Identity, map[string]string, error) {
	var base corev1.ConfigMap
	if err := c.Client.Get(ctx, client.ObjectKey{Namespace: c.Namespace, Name: "ambit-access-log-base"}, &base); err != nil {
		return capture.Identity{}, nil, fmt.Errorf("read the access-log settings: %w", err)
	}
	var spec struct {
		Frontend struct {
			AccessLog struct {
				Attributes struct {
					Add []any `json:"add"`
				} `json:"attributes"`
			} `json:"accessLog"`
		} `json:"frontend"`
	}
	if err := yaml.Unmarshal([]byte(base.Data["spec.yaml"]), &spec); err != nil {
		return capture.Identity{}, nil, fmt.Errorf("the access-log settings: %w", err)
	}
	id, err := capture.IdentityFromAccessLog(spec.Frontend.AccessLog.Attributes.Add)
	if err != nil {
		return capture.Identity{}, nil, err
	}
	var models v1.ModelList
	if err := c.Client.List(ctx, &models, client.InNamespace(c.Namespace)); err != nil {
		return capture.Identity{}, nil, err
	}
	wire := map[string]string{}
	for _, m := range models.Items {
		wire[m.Name] = m.Spec.Model
	}
	return id, wire, nil
}

// ErrNotActive: the window is not Active (it ended, was stopped, or does not exist).
var ErrNotActive = errors.New("the capture window is not active")

// Stop stops an Active window at once. By is the admin's email, or "ambit-console" for an automatic stop. A window that is not
// Active is left as it is and ErrNotActive says so.
func (c *CaptureWindows) Stop(ctx context.Context, name, by, why string) error {
	return c.finish(ctx, name, v1.CaptureStopped, by, why)
}

// finish moves an Active window to Ended or Stopped. Safe to repeat and to race: a window that is not Active stays as it is.
func (c *CaptureWindows) finish(ctx context.Context, name, state, by, why string) error {
	err := retry.RetryOnConflict(retry.DefaultBackoff, func() error {
		var w v1.CaptureWindow
		if err := c.Client.Get(ctx, client.ObjectKey{Namespace: c.Namespace, Name: name}, &w); err != nil {
			if apierrors.IsNotFound(err) {
				return ErrNotActive
			}
			return err
		}
		if w.Status.State != v1.CaptureActive {
			return ErrNotActive
		}
		if err := checkDecisionFence(ctx); err != nil {
			return err
		}
		w.Status.State = state
		if state == v1.CaptureStopped {
			at := metav1.NewTime(c.now())
			w.Status.Stopped = v1.CaptureStop{By: by, At: &at, Why: why}
		}
		return c.Client.Status().Update(ctx, &w)
	})
	if err == nil {
		c.poke()
	}
	return err
}

// Sweep does what must happen without an admin: windows past their end become Ended; with capture turned off every Active window is
// stopped ("capture disabled"); a window whose admin was offboarded is stopped; a window that never became Active is stopped. It
// returns when the next window ends (zero: none).
func (c *CaptureWindows) Sweep(ctx context.Context) (next time.Time, err error) {
	all, err := c.Windows(ctx)
	if err != nil {
		return time.Time{}, err
	}
	offboarded := c.offboarded(ctx)
	now := c.now()
	var errs []error
	for i := range all {
		w := &all[i]
		var state, why string
		switch {
		case w.Status.State == "" && now.Sub(w.CreationTimestamp.Time) > time.Minute:
			state, why = v1.CaptureStopped, "the start did not finish"
		case w.Status.State != v1.CaptureActive:
			continue
		case !c.Settings.Enabled:
			state, why = v1.CaptureStopped, "capture disabled"
		case !now.Before(w.Spec.End.Time):
			state = v1.CaptureEnded
		case slices.Contains(offboarded, w.Spec.StartedBy):
			state, why = v1.CaptureStopped, "the admin who started the window was offboarded or is held"
		default:
			if next.IsZero() || w.Spec.End.Time.Before(next) {
				next = w.Spec.End.Time
			}
			continue
		}
		if w.Status.State == "" { // never Active: it goes straight to Stopped, so that the controller never sees it Active
			at := metav1.NewTime(now)
			w.Status.State, w.Status.Stopped = v1.CaptureStopped, v1.CaptureStop{By: "ambit-console", At: &at, Why: why}
			if err := c.Client.Status().Update(ctx, w); err != nil {
				errs = append(errs, err)
				continue
			}
			slog.Info("capture window finished", "window", w.Name, "state", state, "why", why)
			continue
		}
		by := ""
		if state == v1.CaptureStopped {
			by = "ambit-console"
		}
		if err := c.finish(ctx, w.Name, state, by, why); err != nil && !errors.Is(err, ErrNotActive) {
			errs = append(errs, err)
			continue
		}
		slog.Info("capture window finished", "window", w.Name, "state", state, "why", why)
	}
	return next, errors.Join(errs...)
}

// offboarded is the lower-case emails the SCIM receiver has deactivated (ambit-offboarded), and the held addresses (key held:
// they wait for an admin's decision, so a window of theirs stops like an offboarded admin's).
func (c *CaptureWindows) offboarded(ctx context.Context) []string {
	var cm corev1.ConfigMap
	err := c.Client.Get(ctx, client.ObjectKey{Namespace: c.Namespace, Name: OffboardedConfigMap}, &cm)
	if apierrors.IsNotFound(err) {
		c.offboardedLast = nil
		return nil
	}
	if err != nil {
		slog.Warn("capture: the offboarding list is not readable; the last good list stays in force", "err", err)
		return c.offboardedLast
	}
	var emails []string
	if raw := cm.Data["emails"]; raw != "" {
		if err := json.Unmarshal([]byte(raw), &emails); err != nil {
			slog.Warn("capture: data.emails is not a JSON list; the last good offboarding list stays in force", "err", err)
			return c.offboardedLast
		}
	}
	held, err := readHeldList(&cm)
	if err != nil {
		slog.Warn("capture: data.held is not a JSON list; the last good offboarding list stays in force", "err", err)
		return c.offboardedLast
	}
	emails = append(emails, held...)
	for i, e := range emails {
		emails[i] = strings.ToLower(strings.TrimSpace(e))
	}
	c.offboardedLast = emails
	return emails
}

// WindowsNaming returns the Active windows whose scope names the address among its people.
func (c *CaptureWindows) WindowsNaming(ctx context.Context, email string) ([]v1.CaptureWindow, error) {
	all, err := c.Windows(ctx)
	if err != nil {
		return nil, err
	}
	var out []v1.CaptureWindow
	for _, w := range all {
		if w.Status.State != v1.CaptureActive {
			continue
		}
		if slices.ContainsFunc(w.Spec.Scope.People, func(p string) bool { return strings.EqualFold(strings.TrimSpace(p), email) }) {
			out = append(out, w)
		}
	}
	return out, nil
}

// EndNaming ends the Active windows that name the address (the path of an admin's "end window"). It is safe to repeat.
func (c *CaptureWindows) EndNaming(ctx context.Context, email, by, why string) (int, error) {
	ws, err := c.WindowsNaming(ctx, email)
	if err != nil {
		return 0, err
	}
	n := 0
	var errs []error
	for _, w := range ws {
		switch err := c.Stop(ctx, w.Name, by, why); {
		case err == nil:
			n++
		case !errors.Is(err, ErrNotActive):
			errs = append(errs, err)
		}
	}
	return n, errors.Join(errs...)
}

// captureRetry is the wait after the failed-th failure in a row (0 is the first): 5 s, doubling, up to 5 minutes.
func captureRetry(failed int) time.Duration { return min(5*time.Second<<min(failed, 6), 5*time.Minute) }

// Run sweeps until ctx ends: at the next end, when a window starts or stops, and at least every 30 seconds.
//
// A sweep that fails (for example the CaptureWindow CRD is missing because ambit-crds was not upgraded first) is tried again after 5
// seconds, then after twice as long each time, up to 5 minutes; the first success starts over.
func (c *CaptureWindows) Run(ctx context.Context) {
	failed := 0
	for {
		wait := 30 * time.Second
		next, err := c.Sweep(ctx)
		switch {
		case err != nil:
			wait = captureRetry(failed)
			if failed++; failed == 1 || wait == 5*time.Minute {
				slog.Error("capture sweep", "err", err, "retry in", wait)
			}
		case !next.IsZero():
			failed = 0
			wait = min(max(next.Sub(c.now()), 100*time.Millisecond), wait)
		default:
			failed = 0
		}
		select {
		case <-ctx.Done():
			return
		case <-c.wakeCh():
		case <-time.After(wait):
		}
	}
}

// SetCounts writes what a window holds into its status (calls, bytes, people). The views and downloads that 5c counts stay as they are.
func (c *CaptureWindows) SetCounts(ctx context.Context, name string, calls, bytes, people int64) error {
	return retry.RetryOnConflict(retry.DefaultBackoff, func() error {
		var w v1.CaptureWindow
		if err := c.Client.Get(ctx, client.ObjectKey{Namespace: c.Namespace, Name: name}, &w); err != nil {
			return client.IgnoreNotFound(err)
		}
		if w.Status.Captured.Calls == calls && w.Status.Captured.Bytes == bytes && w.Status.Captured.People == people {
			return nil
		}
		w.Status.Captured.Calls, w.Status.Captured.Bytes, w.Status.Captured.People = calls, bytes, people
		return c.Client.Status().Update(ctx, &w)
	})
}

// ReadCaptureState returns the reader of ambit-capture-state, the ConfigMap in which the controller says which windows in force are in the
// gateway's filter. A ConfigMap that is not there is an empty state (the controller has not written it yet).
func ReadCaptureState(c client.Reader, namespace string) func(context.Context) (capture.State, error) {
	return func(ctx context.Context) (capture.State, error) {
		var cm corev1.ConfigMap
		if err := c.Get(ctx, client.ObjectKey{Namespace: namespace, Name: capture.StateConfigMap}, &cm); err != nil {
			if apierrors.IsNotFound(err) {
				return capture.State{}, nil
			}
			return capture.State{}, err
		}
		return capture.DecodeState(cm.Data[capture.StateKey])
	}
}
