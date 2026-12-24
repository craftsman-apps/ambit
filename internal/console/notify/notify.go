// Package notify posts a short message to one channel that the customer sets in Helm (notifications.*), when something waits
// for an admin or when capture starts, stops or is read (docs/notifications.md).
//
// The channel is the only control other people see at once, so its address comes from Helm only: no console screen edits it,
// and it is read from a Secret file at start. The address is a secret and is never logged or shown.
//
// Sending never slows a console request: Trigger and Capture only put a message in a bounded queue (the oldest message is
// dropped when it is full) and one goroutine delivers it. The queue and the delivery log are in memory, for the one console
// replica the chart allows; a restart empties them.
package notify

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// Event is the name of a kind of message. The names are public API: notifications.events lists them.
type Event string

const (
	// "Needs you" events: something waits for an admin. Sent at once the first time in an hour, then merged (see Trigger).
	ServerRequestWaiting Event = "server_request_waiting"
	ServerToolsChanged   Event = "server_tools_changed"
	AddressHeld          Event = "address_held"
	// Capture events (sessions-design 3.7): one message each, never merged, no limit.
	CaptureStarted    Event = "capture_started"
	CaptureStopped    Event = "capture_stopped"
	CaptureEnded      Event = "capture_ended"
	CaptureViewed     Event = "capture_viewed"
	CaptureDownloaded Event = "capture_downloaded"
	CaptureBulkLimit  Event = "capture_bulk_limit_reached"
	// Budget threshold events: one message each, never merged.
	BudgetWarning Event = "budget_warning"
	BudgetReached Event = "budget_reached"
)

// AllEvents lists every event name, in the order of the docs.
func AllEvents() []Event {
	return []Event{ServerRequestWaiting, ServerToolsChanged, AddressHeld, CaptureStarted, CaptureStopped, CaptureEnded, CaptureViewed, CaptureDownloaded, CaptureBulkLimit, BudgetWarning, BudgetReached}
}

const (
	DefaultTimeout = 5 * time.Second // for one try, the whole request
	MaxTries       = 3               // for one message
	DefaultQueue   = 100
	LogSize        = 200
	needsYouHour   = time.Hour
)

// Message is the JSON body of the POST. Every field is public API. A Slack-style incoming webhook accepts it as it is: it reads
// `text` and ignores the rest. A message has no content of a session, no key and no name of a captured person.
type Message struct {
	Text    string    `json:"text"`              // one plain line
	Event   Event     `json:"event"`             // the name above
	Time    time.Time `json:"time"`              // when the message was made, RFC 3339 in UTC
	Count   int       `json:"count"`             // how many triggers the message stands for: 1, or the sum of a merged hour
	Link    string    `json:"link"`              // the console page of the item
	Actor   string    `json:"actor,omitempty"`   // capture events: the admin who acted
	Scope   string    `json:"scope,omitempty"`   // capture events: the kind of scope: people, groups, agents, servers or models
	Window  string    `json:"window,omitempty"`  // capture events: the name of the window
	Budget  string    `json:"budget,omitempty"`  // budget events: the Budget's name, cleaned
	Percent int       `json:"percent,omitempty"` // budget events: the threshold that was passed, 1 to 100
	Limit   string    `json:"limit,omitempty"`   // budget events: the limit label, e.g. group:dollars:month
}

// BudgetEvent is what a Budget alert hands to Budget. It holds no person, no email and no amount.
type BudgetEvent struct {
	Event   Event     // BudgetWarning (below 100) or BudgetReached (100)
	Budget  string    // the Budget's name
	Limit   string    // label of the limit: group:dollars:month, group:dollars:week, group:dollars:day or group:requests:day
	Window  string    // day, week or month
	What    string    // requests or dollars
	Percent int       // the threshold that was passed
	Ends    time.Time // when the window ends, UTC
}

// CaptureWindowPath is the console page of a capture window, before the window name. P6 registers this address.
const CaptureWindowPath = "/settings/capture/"

// CaptureEvent is what a capture feature (P5, P6) hands to Capture. It cannot hold a captured person, text of a session or a key.
type CaptureEvent struct {
	Event     Event
	Actor     string // the admin who acted (their email); empty for an automatic end
	ScopeKind string // people, groups, agents, servers or models
	Window    string // the name of the window
	Items     int    // how many content items were viewed or downloaded; 0 when it does not apply
}

// Attempt is one try of one message in the delivery log. It has no address and no body.
type Attempt struct {
	Time   time.Time `json:"time"`
	Event  Event     `json:"event"`
	Result string    `json:"result"` // sent, failed or dropped
	Status int       `json:"status"` // the HTTP status; 0 when there was none
	Reason string    `json:"reason,omitempty"`
}

// Summary is what the Dependencies page shows.
type Summary struct {
	Enabled     bool      `json:"enabled"`
	LastSend    *Attempt  `json:"lastSend"`
	LastFailure *Attempt  `json:"lastFailure"`
	Dropped     uint64    `json:"dropped"` // messages lost because the queue was full, since the console started
	Log         []Attempt `json:"log"`     // the last 200 attempts, newest first
}

// Config is the setting of one notifier. Lookup, RootCAs, AllowLoopback, Wait, Timeout, QueueSize and Now are for tests.
type Config struct {
	URL           string
	PublicURL     string // the console's address, for links
	Events        map[Event]bool
	RatePerHour   int // messages per "Needs you" kind per hour (at least 1)
	QueueSize     int
	Timeout       time.Duration
	Wait          func(try int) time.Duration // the wait after try 1, 2, ...; default 1 s, 3 s
	Now           func() time.Time
	Lookup        func(context.Context, string) ([]netip.Addr, error)
	RootCAs       *x509.CertPool
	AllowLoopback bool // tests only: a receiver on 127.0.0.1. FromEnv never sets it.
}

var notifyTotal = promauto.NewCounterVec(prometheus.CounterOpts{Name: "ambit_console_notify_total",
	Help: "Tries to deliver a notification message, by result: sent, failed (each try that did not deliver) or dropped (a message lost because the queue was full)."},
	[]string{"result"})

func init() {
	for _, r := range []string{"sent", "failed", "dropped"} {
		notifyTotal.WithLabelValues(r) // the series exist from the start, so that an increase is seen from the first failure
	}
}

type kindState struct {
	start   time.Time // the first message of this hour
	sent    int
	pending int // triggers not sent yet; sent as one message when the hour ends
}

// Notifier delivers messages. A nil *Notifier is a notifier that is off: every method does nothing.
type Notifier struct {
	cfg    Config
	client *http.Client

	mu      sync.Mutex
	queue   []Message
	kinds   map[Event]*kindState
	log     []Attempt // newest last
	dropped uint64
	closing bool

	wake    chan struct{}
	stop    chan struct{}
	done    chan struct{}
	started bool
	runCtx  context.Context
	abort   context.CancelFunc
}

// New checks cfg and builds a notifier. It starts nothing: call Start.
func New(cfg Config) (*Notifier, error) {
	u, err := parseURL(cfg.URL, cfg.AllowLoopback)
	if err != nil {
		return nil, err
	}
	cfg.URL = u
	cfg.PublicURL = strings.TrimRight(cfg.PublicURL, "/")
	if cfg.RatePerHour < 1 {
		cfg.RatePerHour = 1
	}
	if cfg.QueueSize < 1 {
		cfg.QueueSize = DefaultQueue
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = DefaultTimeout
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Wait == nil {
		cfg.Wait = func(try int) time.Duration { return time.Duration(1+2*(try-1)) * time.Second }
	}
	if cfg.Events == nil {
		cfg.Events = map[Event]bool{}
		for _, e := range AllEvents() {
			cfg.Events[e] = true
		}
	}
	n := &Notifier{cfg: cfg, client: newClient(cfg.Timeout, cfg.Lookup, cfg.RootCAs, cfg.AllowLoopback), kinds: map[Event]*kindState{},
		wake: make(chan struct{}, 1), stop: make(chan struct{}), done: make(chan struct{})}
	n.runCtx, n.abort = context.WithCancel(context.Background())
	return n, nil
}

// FromEnv builds the notifier from the console's environment: nil (and no goroutine) when AMBIT_NOTIFY_ENABLED is not "true".
// The address is read from the file AMBIT_NOTIFY_URL_FILE, a mounted Secret. AMBIT_NOTIFY_EVENTS is a comma-separated list
// ("-" for none; empty for every event); AMBIT_NOTIFY_RATE_PER_HOUR is a whole number of at least 1.
func FromEnv(getenv func(string) string, publicURL string) (*Notifier, error) {
	if getenv("AMBIT_NOTIFY_ENABLED") != "true" {
		return nil, nil
	}
	file := getenv("AMBIT_NOTIFY_URL_FILE")
	if file == "" {
		return nil, errors.New("notifications: AMBIT_NOTIFY_URL_FILE is required")
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil, errors.New("notifications: the webhook address file cannot be read (notifications.webhook.existingSecret and key)")
	}
	cfg := Config{URL: string(raw), PublicURL: publicURL, RatePerHour: 1}
	if v := getenv("AMBIT_NOTIFY_RATE_PER_HOUR"); v != "" {
		if cfg.RatePerHour, err = strconv.Atoi(v); err != nil || cfg.RatePerHour < 1 {
			return nil, fmt.Errorf("notifications: AMBIT_NOTIFY_RATE_PER_HOUR is %q; it must be a whole number of at least 1", v)
		}
	}
	if v := strings.TrimSpace(getenv("AMBIT_NOTIFY_EVENTS")); v != "" {
		cfg.Events = map[Event]bool{}
		for _, name := range strings.Split(v, ",") {
			if name = strings.TrimSpace(name); name == "-" {
				continue
			} else if !slices.Contains(AllEvents(), Event(name)) {
				return nil, fmt.Errorf("notifications: %q is not an event name", name)
			}
			cfg.Events[Event(name)] = true
		}
	}
	return New(cfg)
}

// Start runs the delivery goroutine.
func (n *Notifier) Start() {
	if n == nil {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.started || n.closing {
		return
	}
	n.started = true
	go n.run()
	go n.tickLoop()
}

// Close stops taking messages and sends what is queued, one try each, until ctx ends; then it cancels the try in progress.
// Merged "Needs you" messages whose hour is not over are not sent. It returns when the goroutine has ended.
func (n *Notifier) Close(ctx context.Context) {
	if n == nil {
		return
	}
	n.mu.Lock()
	if n.closing {
		n.mu.Unlock()
		return
	}
	n.tickLocked(n.cfg.Now()) // a summary whose hour is over is not lost
	n.closing = true
	started := n.started
	n.mu.Unlock()
	close(n.stop)
	if !started {
		return
	}
	select {
	case <-n.done:
	case <-ctx.Done():
		n.abort()
		<-n.done
	}
}

// Trigger counts one "Needs you" trigger of kind ev. The first one in an hour is sent at once with count 1 (up to
// RatePerHour messages an hour); the others are sent as one message at the end of that hour, with their count.
func (n *Notifier) Trigger(ev Event) {
	if n == nil || !n.cfg.Events[ev] {
		return
	}
	now := n.cfg.Now()
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closing {
		return
	}
	if ev == AddressHeld { // one message for each newly held address, never merged or limited (U16)
		n.enqueue(n.build(ev, 1, now, CaptureEvent{}))
		return
	}
	s := n.kinds[ev]
	if s == nil {
		s = &kindState{}
		n.kinds[ev] = s
	}
	n.roll(ev, s, now)
	switch {
	case s.start.IsZero(): // a new hour: this trigger is sent at once
		*s = kindState{start: now, sent: 1}
		n.enqueue(n.build(ev, 1, now, CaptureEvent{}))
	case s.sent < n.cfg.RatePerHour:
		s.sent++
		n.enqueue(n.build(ev, 1, now, CaptureEvent{}))
	default:
		s.pending++
	}
}

// roll ends the hour of s when it is over; the caller holds n.mu. What waited goes out as one message with its count, and that
// message is the first message of the next hour (so the limit per hour holds). With nothing waiting, the kind is quiet again
// and its next trigger is sent at once.
func (n *Notifier) roll(ev Event, s *kindState, now time.Time) {
	if s.start.IsZero() || now.Before(s.start.Add(needsYouHour)) {
		return
	}
	c := s.pending
	if c == 0 {
		*s = kindState{}
		return
	}
	*s = kindState{start: now, sent: 1}
	n.enqueue(n.build(ev, c, now, CaptureEvent{}))
}

// Sends reports whether a kind of event is on. A nil notifier (notifications off) sends nothing.
func (n *Notifier) Sends(ev Event) bool { return n != nil && n.cfg.Events[ev] }

// Budget sends one message for a Budget threshold, at once: never merged and never limited. A nil notifier or an
// event outside notifications.events sends nothing.
func (n *Notifier) Budget(e BudgetEvent) {
	if n == nil || (e.Event != BudgetWarning && e.Event != BudgetReached) || !n.cfg.Events[e.Event] {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closing {
		return
	}
	n.enqueue(n.buildBudget(e, n.cfg.Now()))
}

// Capture sends one message for a capture event, at once: never merged, never limited.
func (n *Notifier) Capture(e CaptureEvent) {
	if n == nil || !n.cfg.Events[e.Event] {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closing {
		return
	}
	n.enqueue(n.build(e.Event, 1, n.cfg.Now(), e))
}

// tick sends the merged message of every kind whose hour is over. Its own goroutine calls it, so a slow delivery never delays it.
func (n *Notifier) tick() {
	now := n.cfg.Now()
	n.mu.Lock()
	defer n.mu.Unlock()
	n.tickLocked(now)
}

func (n *Notifier) tickLocked(now time.Time) {
	if n.closing {
		return
	}
	for ev, s := range n.kinds {
		n.roll(ev, s, now)
	}
}

// enqueue adds a message; the caller holds n.mu. A full queue loses its oldest message.
func (n *Notifier) enqueue(m Message) {
	if len(n.queue) >= n.cfg.QueueSize {
		old := n.queue[0]
		n.queue = n.queue[1:]
		n.dropped++
		notifyTotal.WithLabelValues("dropped").Inc()
		n.record(Attempt{Time: n.cfg.Now().UTC(), Event: old.Event, Result: "dropped", Reason: "queue full"})
		slog.Warn("notification dropped: the queue is full", "event", old.Event)
	}
	n.queue = append(n.queue, m)
	select {
	case n.wake <- struct{}{}:
	default:
	}
}

// record adds to the delivery log; the caller holds n.mu.
func (n *Notifier) record(a Attempt) {
	n.log = append(n.log, a)
	if len(n.log) > LogSize {
		n.log = n.log[len(n.log)-LogSize:]
	}
}

// Summary returns the delivery log and its totals.
func (n *Notifier) Summary() Summary {
	if n == nil {
		return Summary{Log: []Attempt{}}
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	s := Summary{Enabled: true, Dropped: n.dropped, Log: make([]Attempt, 0, len(n.log))}
	for i := len(n.log) - 1; i >= 0; i-- {
		a := n.log[i]
		s.Log = append(s.Log, a)
		if a.Result == "sent" && s.LastSend == nil {
			s.LastSend = &a
		}
		if a.Result == "failed" && s.LastFailure == nil {
			s.LastFailure = &a
		}
	}
	return s
}

func (n *Notifier) pop() (Message, bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(n.queue) == 0 {
		return Message{}, false
	}
	m := n.queue[0]
	n.queue = n.queue[1:]
	return m, true
}

func (n *Notifier) tickLoop() {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-t.C:
			n.tick()
		case <-n.stop:
			return
		}
	}
}

func (n *Notifier) run() {
	defer close(n.done)
	for {
		for {
			m, ok := n.pop()
			if !ok {
				break
			}
			n.deliver(m)
		}
		select {
		case <-n.wake:
		case <-n.stop:
			for { // the console is stopping: one try for each message that is left
				m, ok := n.pop()
				if !ok || n.runCtx.Err() != nil {
					return
				}
				n.deliver(m)
			}
		}
	}
}

func (n *Notifier) stopping() bool {
	select {
	case <-n.stop:
		return true
	default:
		return false
	}
}

// deliver sends one message: up to MaxTries tries with a growing wait. A 5xx, 408, 429 or a network error is tried again;
// any other answer (a 3xx, a 404, a 401) will not change, so it is not.
func (n *Notifier) deliver(m Message) {
	body, _ := json.Marshal(m)
	for try := 1; try <= MaxTries; try++ {
		status, reason := n.post(body)
		a := Attempt{Time: n.cfg.Now().UTC(), Event: m.Event, Status: status, Result: "sent", Reason: reason}
		if reason != "" {
			a.Result = "failed"
		}
		n.mu.Lock()
		n.record(a)
		n.mu.Unlock()
		notifyTotal.WithLabelValues(a.Result).Inc()
		if reason == "" {
			return
		}
		retry := status == 0 || status >= 500 || status == http.StatusRequestTimeout || status == http.StatusTooManyRequests
		slog.Warn("notification not delivered", "event", m.Event, "try", try, "status", status, "reason", reason, "retry", retry && try < MaxTries)
		if !retry || try == MaxTries || n.stopping() {
			return
		}
		select {
		case <-time.After(n.cfg.Wait(try)):
		case <-n.stop:
			return
		}
	}
}

// post makes one try. It returns the HTTP status (0 when there was none) and "" for a success or a fixed word for the failure.
// Go's own error text holds the address, so it is never kept.
func (n *Notifier) post(body []byte) (int, string) {
	req, err := http.NewRequestWithContext(n.runCtx, http.MethodPost, n.cfg.URL, bytes.NewReader(body))
	if err != nil {
		return 0, "bad request"
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "ambit-console")
	resp, err := n.client.Do(req)
	if err != nil {
		return 0, reasonOf(err)
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode/100 != 2 {
		return resp.StatusCode, "unexpected answer"
	}
	return resp.StatusCode, ""
}
