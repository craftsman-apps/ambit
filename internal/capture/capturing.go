package capture

import (
	"context"
	"log/slog"
	"sync"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
)

// StateEvery is how often the receiver reads the state that the controller published (StateConfigMap).
const StateEvery = 2 * time.Second

// Capturing says whether the receiver may store the calls of a window: the controller lists the window as in the gateway's filter (StateConfigMap).
// A window that is Active but not in the filter (its model scope is not safe, the TLS policy is not attached yet, no room in the filter) is a window
// that does not capture, and a call that fits its scope was exported for another window: the receiver must not store it there ("no content unless a
// window captures it").
type Capturing interface {
	Captures(w *v1.CaptureWindow) bool
}

// ConfigMapState reads the state of the controller every few seconds and answers Capturing. It fails closed: before the first successful read, and when
// the last successful read is older than KeysMaxAge, no window captures.
type ConfigMapState struct {
	Client    kubernetes.Interface
	Namespace string
	Now       func() time.Time // nil: time.Now

	mu       sync.Mutex
	lastOK   *time.Time           // the start of the last successful read
	listed   map[string]bool      // the windows in Capturing at that read
	lastSeen map[string]time.Time // for each window, the start of the last read that listed it
}

func (c *ConfigMapState) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// Load reads the state once. The receiver calls it before it takes spans.
func (c *ConfigMapState) Load(ctx context.Context) { c.refresh(ctx) }

// Run reads the state until ctx ends.
func (c *ConfigMapState) Run(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			c.refresh(ctx)
		}
	}
}

func (c *ConfigMapState) refresh(ctx context.Context) {
	started := c.now()
	listed := map[string]bool{}
	cm, err := c.Client.CoreV1().ConfigMaps(c.Namespace).Get(ctx, StateConfigMap, metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err): // the controller has published nothing: no window is in its filter
	case err != nil:
		slog.Warn("capture: cannot read the state of the windows; the last one is kept, and nothing is stored when it is older than 20 seconds", "err", err)
		return
	default:
		st, derr := DecodeState(cm.Data[StateKey])
		if derr != nil && cm.Data[StateKey] != "" {
			slog.Warn("capture: the state of the windows cannot be read; nothing is stored until it can", "err", derr)
			return
		}
		for _, name := range st.Capturing {
			listed[name] = true
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.lastSeen == nil {
		c.lastSeen = map[string]time.Time{}
	}
	for name := range listed {
		c.lastSeen[name] = started
	}
	c.listed, c.lastOK = listed, &started
}

// Captures: the window is in the filter now; or its end has passed and it was in the filter until the end. The gateway exports a call when it ends, and a
// call that started before the end of the window can end up to LateCalls after it, when the controller has taken the window out of the filter
// already. A window that left the filter earlier than a few seconds before its end does not take late calls. The memory of the last read is
// kept in this process only, so a receiver that restarted loses the late calls of the windows that just ended (nothing is stored wrongly).
func (c *ConfigMapState) Captures(w *v1.CaptureWindow) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.lastOK == nil || c.now().Sub(*c.lastOK) > KeysMaxAge {
		return false
	}
	if c.listed[w.Name] {
		return true
	}
	seen, ok := c.lastSeen[w.Name]
	return ok && !c.now().Before(w.Spec.End.Time) && !seen.Before(w.Spec.End.Add(-2*StateEvery-time.Second))
}
