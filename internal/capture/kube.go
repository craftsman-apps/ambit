package capture

import (
	"context"
	"crypto/ecdh"
	"crypto/tls"
	"encoding/base64"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
)

// PubKeysConfigMap is the ConfigMap with the public keys. Only the console writes it (admission policy ambit-capture-keys-writer);
// ambit-capture reads it and can read nothing else of the keys: it has no right on Secrets.
const PubKeysConfigMap = "ambit-capture-pubkeys"

// LateCalls is how long after its end a window still takes the spans of calls that started before the end: the gateway exports a span
// when the call ends, and a model call can run for minutes. It is shorter than the console's wait before it destroys the keys.
const LateCalls = 5 * time.Minute

// KubeWindows reads the windows and the Models from the cache of the API server. It returns the windows that are Active and started by an
// admin and that the controller lists as capturing (State), and the windows that Ended less than LateCalls ago and were capturing until their end. A window that is not there, or is Stopped or Deleted, stores nothing, and
// Matches still checks that the call started in [start, end).
type KubeWindows struct {
	Client    client.Reader // a cached reader
	Namespace string
	Now       func() time.Time // nil: time.Now
	// State says which windows capture (the controller's list of the windows in the gateway's filter). A window that is not in it takes no span, so
	// a call that fits its scope but was exported for another window is not stored in it. Nil: no such check (tests only; the receiver sets it).
	State Capturing
}

func (k KubeWindows) Active() ([]v1.CaptureWindow, map[string]string) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var list v1.CaptureWindowList
	if err := k.Client.List(ctx, &list, client.InNamespace(k.Namespace)); err != nil {
		slog.Error("capture: cannot list the windows; nothing is stored until it works", "err", err)
		return nil, nil
	}
	now := time.Now()
	if k.Now != nil {
		now = k.Now()
	}
	var active []v1.CaptureWindow
	for _, w := range list.Items {
		if w.Spec.StartedBy == "" {
			continue
		}
		// Also an Active window stops taking spans LateCalls after its end: the console may be down and not have ended it.
		if (w.Status.State == v1.CaptureActive || w.Status.State == v1.CaptureEnded) && now.Before(w.Spec.End.Add(LateCalls)) && (k.State == nil || k.State.Captures(&w)) {
			active = append(active, w)
		}
	}
	wire := map[string]string{}
	var models v1.ModelList
	if len(active) > 0 && k.Client.List(ctx, &models, client.InNamespace(k.Namespace)) == nil {
		for _, m := range models.Items {
			wire[m.Name] = m.Spec.Model
		}
	}
	return active, wire
}

// ConfigMapKeys reads the public keys from the ConfigMap PubKeysConfigMap every few seconds.
//
//	salt              base64 of the install salt (makes the subject hash)
//	window.<name>     base64 of the X25519 public key of the window
//	erased.<hash>     present: the person with this subject hash was erased
//
// This is the format for one key pair per window. The keys design (per window or per subject) decides it; PublicKey is the only place
// that depends on it.
type ConfigMapKeys struct {
	Client    kubernetes.Interface
	Namespace string
	Now       func() time.Time // nil: time.Now
	snap      atomic.Pointer[keySnapshot]
	lastOK    atomic.Pointer[time.Time] // the start of the last successful read, with its monotonic reading (a step of the wall clock must not make old keys look new); nil: never
	once      sync.Once
}

// KeysMaxAge is how old the last successful read of the public keys may be before the receiver stores nothing. An erasure marker is
// written to the ConfigMap by the console, which then waits 45 seconds before it counts the erasure as done: that wait is a guarantee
// only while every receiver reads the ConfigMap at least every 5 seconds, or stops writing.
const KeysMaxAge = 20 * time.Second

// now is time.Now(), which carries a monotonic reading: Sub then ignores steps of the wall clock. A test clock has none.
func (c *ConfigMapKeys) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// Fresh says that the last successful read of the ConfigMap is not older than KeysMaxAge. It is false before the first read.
func (c *ConfigMapKeys) Fresh() bool {
	last := c.lastOK.Load()
	return last != nil && c.now().Sub(*last) <= KeysMaxAge
}

type keySnapshot struct {
	salt   []byte
	keys   map[string]*ecdh.PublicKey
	erased map[string]bool
}

// Run refreshes the keys until ctx ends. Call Load once before the receiver takes spans.
func (c *ConfigMapKeys) Run(ctx context.Context, every time.Duration) {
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

// Load reads the keys once. The receiver calls it before it takes spans and before it says it is ready: a span that arrives with no salt
// is dropped.
func (c *ConfigMapKeys) Load(ctx context.Context) { c.refresh(ctx) }

func (c *ConfigMapKeys) refresh(ctx context.Context) {
	started := c.now() // the keys are as old as the start of the read: a slow answer does not make an old copy new
	cm, err := c.Client.CoreV1().ConfigMaps(c.Namespace).Get(ctx, PubKeysConfigMap, metav1.GetOptions{})
	if err != nil {
		slog.Warn("capture: cannot read the public keys; the last ones are kept, and nothing is stored when they are older than 20 seconds", "err", err)
		return
	}
	c.snap.Store(parseKeys(cm))
	c.lastOK.Store(&started)
}

func parseKeys(cm *corev1.ConfigMap) *keySnapshot {
	s := &keySnapshot{keys: map[string]*ecdh.PublicKey{}, erased: map[string]bool{}}
	if v, err := base64.StdEncoding.DecodeString(cm.Data["salt"]); err == nil {
		s.salt = v
	}
	for k, v := range cm.Data {
		switch {
		case strings.HasPrefix(k, "window."):
			raw, err := base64.StdEncoding.DecodeString(v)
			if err != nil {
				continue
			}
			if pub, err := ecdh.X25519().NewPublicKey(raw); err == nil {
				s.keys[strings.TrimPrefix(k, "window.")] = pub
			}
		case strings.HasPrefix(k, "erased."):
			s.erased[strings.TrimPrefix(k, "erased.")] = true
		}
	}
	return s
}

func (c *ConfigMapKeys) get() *keySnapshot {
	if s := c.snap.Load(); s != nil {
		return s
	}
	return &keySnapshot{}
}

func (c *ConfigMapKeys) PublicKey(window, _ string) (*ecdh.PublicKey, bool) {
	k, ok := c.get().keys[window]
	return k, ok
}
func (c *ConfigMapKeys) Salt() []byte               { return c.get().salt }
func (c *ConfigMapKeys) Erased(subject string) bool { return c.get().erased[subject] }

// ReloadingCert serves the certificate in the files, and reads them again when they change (the kubelet updates a mounted Secret).
type ReloadingCert struct {
	CertFile, KeyFile string
	mu                sync.Mutex
	cert              *tls.Certificate
	loaded            time.Time
}

func (r *ReloadingCert) GetCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cert == nil || time.Since(r.loaded) > time.Minute {
		c, err := tls.LoadX509KeyPair(r.CertFile, r.KeyFile)
		if err != nil {
			if r.cert != nil {
				return r.cert, nil // keep serving the old one
			}
			return nil, err
		}
		r.cert, r.loaded = &c, time.Now()
	}
	return r.cert, nil
}
