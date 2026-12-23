package console

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/controller"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// ToolReader reads the tools of per-user servers with one admin's own grant, given with their consent.
// The token never leaves the console: the controller receives the tool list only (port 8083).
type ToolReader struct {
	Conns     *Connections
	Namespace string
	// Keys reads the address's current person and the migration window (the person-checked grant lookups). nil: fail closed.
	Keys *KeyService
	List func(ctx context.Context, hc *http.Client, endpoint, transport, bearer string) ([]v1.Tool, error)
	TTL  time.Duration
	// ReadBudget is how long the handler for the controller takes to answer (0: toolReadBudget).
	ReadBudget time.Duration

	consent sync.RWMutex // write: SetReader/ClearReader; read: a whole Tools call, so consent cannot change mid-read
	mu      sync.Mutex
	gen     uint64                 // bumped by every consent change
	cache   map[string]ToolsResult // key: server UID + "\n" + URL + "\n" + reader
}

type ToolsResult struct {
	Tools  []v1.Tool `json:"tools"`
	Reader string    `json:"reader"`
	ReadAt time.Time `json:"readAt"`
}

var (
	ErrNoReader = errors.New("no reader")
	errNotBound = errors.New("server is not bound to its connection; set the app's server URL")
	errNoServer = errors.New("no such server")
)

// consentErr is a reason the signed-in admin cannot give consent (not connected, connected for another URL).
type consentErr string

func (e consentErr) Error() string { return string(e) }

func (t *ToolReader) server(ctx context.Context, name string) (*v1.Server, error) {
	var s v1.Server
	err := t.Conns.Client.Get(ctx, client.ObjectKey{Namespace: t.Namespace, Name: name}, &s)
	if apierrors.IsNotFound(err) {
		return nil, errNoServer
	}
	return &s, err
}

// bound: the reader's token may only go to the URL its Connection is bound to.
func (t *ToolReader) bound(ctx context.Context, s *v1.Server) error {
	conn, err := t.Conns.connection(ctx, s.Spec.Connection)
	if err != nil {
		return err
	}
	if conn.Spec.ServerURL == "" || conn.Spec.ServerURL != controller.Endpoint(*s) {
		return errNotBound
	}
	return nil
}

func (t *ToolReader) keys() *KeyService {
	if t.Keys != nil {
		return t.Keys
	}
	if t.Conns != nil {
		return t.Conns.Keys
	}
	return nil
}

// grantFor returns the address's grant for conn only when it counts for the address's current person (a held address has
// none; a legacy grant counts only inside the migration window). Fail closed without the key service or on an unreadable record.
func (t *ToolReader) grantFor(ctx context.Context, email, conn string) (*Grant, bool, error) {
	k := t.keys()
	if k == nil {
		return nil, false, errors.New("the tool reader has no key service")
	}
	cur, held, err := k.CurrentPerson(ctx, email)
	if err != nil {
		return nil, false, err
	}
	if held {
		return nil, true, nil
	}
	legacy, err := k.legacyAllowed(ctx, email, cur)
	if err != nil {
		return nil, true, err
	}
	g, err := t.Conns.Store.Get(ctx, email, conn, cur, legacy)
	if err != nil {
		return nil, true, err
	}
	return g, true, nil
}

func (t *ToolReader) changed() {
	t.mu.Lock()
	t.gen++
	t.cache = nil
	t.mu.Unlock()
}

// usableFor: a connected grant issued for this server's URL.
func usableFor(g *Grant, s *v1.Server) error {
	if g == nil || g.State != grantConnectedState {
		return consentErr("connect " + s.Spec.Connection + " with your own account first")
	}
	if g.ServerURL != controller.Endpoint(*s) {
		return consentErr("your connection to " + s.Spec.Connection + " was made for another server; reconnect it")
	}
	return nil
}

// editGrant changes one grant under its own lock and re-reads it there, so a renewal or revocation running
// at the same time is neither overwritten nor undone. A grant that is gone or that accept refuses is left alone.
func (t *ToolReader) editGrant(ctx context.Context, email, conn string, accept func(*Grant) bool, edit func(*Grant) error) error {
	defer t.Conns.lockGrant(email, conn)()
	g, err := t.Conns.Store.GetAny(ctx, email, conn)
	if err != nil {
		return err
	}
	if g != nil && accept != nil && !accept(g) {
		return ErrNoReader
	}
	if err := edit(g); err != nil || g == nil {
		return err
	}
	return t.Conns.Store.Put(ctx, g)
}

// SetReader records the signed-in admin's consent for server with their own person's grant, replacing any other reader.
func (t *ToolReader) SetReader(ctx context.Context, sess Session, server string) error {
	t.consent.Lock()
	defer t.consent.Unlock()
	defer t.changed()
	k := t.keys()
	if k == nil {
		return errors.New("the tool reader has no key service")
	}
	s, err := t.server(ctx, server)
	if err != nil {
		return err
	}
	if err := t.bound(ctx, s); err != nil {
		return err
	}
	legacy, err := k.legacyAllowed(ctx, sess.Email, sess.Person)
	if err != nil {
		return err
	}
	g, err := t.Conns.Store.Get(ctx, sess.Email, s.Spec.Connection, sess.Person, legacy)
	if err != nil {
		return err
	}
	if err := usableFor(g, s); err != nil { // checked first, so a failed set does not clear the current reader
		return err
	}
	if err := t.clear(ctx, s, sess.Email); err != nil {
		return err
	}
	accept := func(g *Grant) bool { return grantMatches(g, sess.Person, legacy) }
	return t.editGrant(ctx, sess.Email, s.Spec.Connection, accept, func(g *Grant) error {
		if err := usableFor(g, s); err != nil { // re-checked under the grant's lock
			return err
		}
		if !slices.Contains(g.ToolReaderFor, string(s.UID)) {
			g.ToolReaderFor = append(g.ToolReaderFor, string(s.UID))
		}
		return nil
	})
}

// ClearReader removes the reader of server, whoever it is (any admin may do this).
func (t *ToolReader) ClearReader(ctx context.Context, server string) error {
	t.consent.Lock()
	defer t.consent.Unlock()
	defer t.changed()
	s, err := t.server(ctx, server)
	if err != nil {
		return err
	}
	return t.clear(ctx, s, "")
}

// clear removes the consent for s from every grant except keep's.
func (t *ToolReader) clear(ctx context.Context, s *v1.Server, keep string) error {
	grants, err := t.Conns.Store.ListAny(ctx, "")
	if err != nil {
		return err
	}
	uid := string(s.UID)
	for _, listed := range grants {
		if listed.Connection != s.Spec.Connection || listed.Email == keep || !slices.Contains(listed.ToolReaderFor, uid) {
			continue
		}
		if err := t.editGrant(ctx, listed.Email, listed.Connection, nil, func(g *Grant) error {
			if g != nil {
				g.ToolReaderFor = slices.DeleteFunc(g.ToolReaderFor, func(u string) bool { return u == uid })
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

// Reader returns the consenting reader if their grant is connected and they are not offboarded.
func (t *ToolReader) Reader(ctx context.Context, server string) (string, bool, error) {
	s, err := t.server(ctx, server)
	if err != nil {
		return "", false, err
	}
	return t.readerOf(ctx, s)
}

func (t *ToolReader) readerOf(ctx context.Context, s *v1.Server) (string, bool, error) {
	grants, err := t.Conns.Store.ListAny(ctx, "")
	if err != nil {
		return "", false, err
	}
	off, err := t.offboarded(ctx)
	if err != nil {
		return "", false, err
	}
	for _, g := range grants {
		if g.Connection != s.Spec.Connection || !slices.Contains(g.ToolReaderFor, string(s.UID)) || g.State != grantConnectedState {
			continue
		}
		if off[strings.ToLower(g.Email)] {
			continue
		}
		// Person-checked Get: a grant that belongs to another person (or a legacy grant after the window) is no consent.
		cur, held, err := t.grantFor(ctx, g.Email, g.Connection)
		if err != nil {
			return "", false, err
		}
		if cur == nil && !held {
			continue
		}
		if cur == nil || cur.State != grantConnectedState || !slices.Contains(cur.ToolReaderFor, string(s.UID)) {
			continue
		}
		return cur.Email, true, nil
	}
	return "", false, nil
}

func (t *ToolReader) offboarded(ctx context.Context) (map[string]bool, error) {
	var cm corev1.ConfigMap
	err := t.Conns.Client.Get(ctx, client.ObjectKey{Namespace: t.Namespace, Name: OffboardedConfigMap}, &cm)
	if apierrors.IsNotFound(err) {
		return map[string]bool{}, nil
	} else if err != nil {
		return nil, err
	}
	// An unreadable list is an error: a held address counts as offboarded and must not stay a reader.
	emails, _ := controller.OffboardedEmails(&cm)
	held, err := readHeldList(&cm)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, e := range emails {
		out[e] = true
	}
	for _, e := range held {
		out[e] = true
	}
	return out, nil
}

// token returns who's access token, taken from the grant only while that same grant (read under its lock)
// still carries the consent and was issued for the server's URL. A reconnected grant carries none.
func (t *ToolReader) token(ctx context.Context, who string, s *v1.Server) (string, *Grant, error) {
	k := t.keys()
	if k == nil {
		return "", nil, errors.New("the tool reader has no key service")
	}
	cur, held, err := k.CurrentPerson(ctx, who)
	if err != nil {
		return "", nil, err
	}
	legacy, err := k.legacyAllowed(ctx, who, cur)
	if err != nil {
		return "", nil, err
	}
	defer t.Conns.lockGrant(who, s.Spec.Connection)()
	g, err := t.Conns.Store.GetAny(ctx, who, s.Spec.Connection)
	if err != nil {
		return "", nil, err
	}
	if g == nil || held || !grantMatches(g, cur, legacy) || !slices.Contains(g.ToolReaderFor, string(s.UID)) {
		return "", nil, ErrNoReader
	}
	tok, g2, err := t.Conns.renewLocked(ctx, g, false)
	if err != nil { // a token may still come with the error (save failed, or a transient failure before expiry)
		slog.Warn("tool reader: grant renewal", "connection", g.Connection, "user", who, "err", redactTokens(err.Error(), g))
	}
	if tok == "" || g2 == nil || g2.ServerURL != controller.Endpoint(*s) {
		return "", nil, ErrNoReader
	}
	return tok, g2, nil
}

// Tools returns the server's tools. Consent and binding are checked on every call, cached or not; the list
// itself is read with the reader's grant at most every TTL.
func (t *ToolReader) Tools(ctx context.Context, server string) (ToolsResult, error) {
	// ponytail: one read lock per call, held across the vendor request (at most 15 s); a consent change waits.
	t.consent.RLock()
	defer t.consent.RUnlock()
	s, err := t.server(ctx, server)
	if err != nil {
		return ToolsResult{}, err
	}
	// Asked before the read, with the time of the request still whole: a vendor that holds the read or the renewal until the time is
	// out must not leave the console without the answer to "was a reader chosen" (the lookups of consent would fail with the same context).
	chosen, cerr := t.chosen(ctx, s)
	res, err := t.read(ctx, s)
	if err != nil && cerr == nil && chosen {
		// An admin chose a reader for this server (their consent is stored, whatever state their grant is in): the controller is told,
		// so that it turns approval of the server's tools on and shows why nothing is read.
		return ToolsResult{}, &chosenErr{err}
	}
	return res, err
}

// chosenErr marks a failed read of a server whose reader was chosen. It unwraps to the cause.
type chosenErr struct{ err error }

func (e *chosenErr) Error() string { return e.err.Error() }
func (e *chosenErr) Unwrap() error { return e.err }

// chosen reports that an admin chose a reader for s: a grant of its connection carries the consent, connected or not, offboarded or not.
func (t *ToolReader) chosen(ctx context.Context, s *v1.Server) (bool, error) {
	grants, err := t.Conns.Store.ListAny(ctx, "")
	if err != nil {
		return false, err
	}
	for _, g := range grants {
		// A stored consent marks the reader as chosen even while the owner is held or the grant belongs to a former person:
		// token use is refused separately; the controller must keep the chosen-reader signal.
		if g.Connection == s.Spec.Connection && slices.Contains(g.ToolReaderFor, string(s.UID)) {
			return true, nil
		}
	}
	return false, nil
}

// read is Tools after the server was found; the caller holds the consent lock.
func (t *ToolReader) read(ctx context.Context, s *v1.Server) (ToolsResult, error) {
	if err := t.bound(ctx, s); err != nil {
		return ToolsResult{}, err
	}
	who, ok, err := t.readerOf(ctx, s)
	if err != nil {
		return ToolsResult{}, err
	}
	if !ok {
		return ToolsResult{}, ErrNoReader
	}
	key := string(s.UID) + "\n" + controller.Endpoint(*s) + "\n" + who
	t.mu.Lock()
	gen := t.gen
	if r, ok := t.cache[key]; ok && time.Since(r.ReadAt) < t.TTL {
		t.mu.Unlock()
		return r, nil
	}
	t.mu.Unlock()
	tok, g, err := t.token(ctx, who, s)
	if err != nil {
		return ToolsResult{}, err
	}
	tools, err := t.List(ctx, nil, controller.Endpoint(*s), s.Spec.Transport, tok)
	if errors.Is(err, controller.ErrVersionRefused) {
		return ToolsResult{}, fmt.Errorf("list tools of %s: %w", controller.Endpoint(*s), controller.ErrVersionRefused)
	}
	if err != nil {
		return ToolsResult{}, fmt.Errorf("list tools of %s: %s", controller.Endpoint(*s), redactTokens(err.Error(), g))
	}
	// Consent may have ended while reading (disconnect, offboarding): then the result is neither cached nor returned.
	t.mu.Lock()
	unchanged := t.gen == gen
	t.mu.Unlock()
	if still, ok, err := t.readerOf(ctx, s); err != nil || !ok || still != who || !unchanged {
		return ToolsResult{}, ErrNoReader
	}
	r := ToolsResult{Tools: tools, Reader: who, ReadAt: time.Now()}
	t.mu.Lock()
	if t.gen == gen {
		if t.cache == nil {
			t.cache = map[string]ToolsResult{}
		}
		t.cache[key] = r
	}
	t.mu.Unlock()
	return r, nil
}

// readerChosenHeader says on a failed answer that an admin chose a reader for the server. The controller turns approval on from it.
const readerChosenHeader = "X-Ambit-Reader-Chosen"

// toolReadBudget is how long the console takes to answer the controller (the renewal of the grant and the read of the vendor together); the
// controller waits 20 s.
const toolReadBudget = 10 * time.Second

func (t *ToolReader) budget() time.Duration {
	if t.ReadBudget > 0 {
		return t.ReadBudget
	}
	return toolReadBudget
}

// cutReason shortens the text of an error that comes from the vendor to 300 bytes (at a character boundary).
func cutReason(s string) string {
	if len(s) <= 300 {
		return s
	}
	s = s[:300]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

// Handler serves tool metadata to the controller on its own port; it never returns a token.
func (t *ToolReader) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/tools/{server}", func(w http.ResponseWriter, r *http.Request) {
		// The controller waits longer than this (20 s), so that it always gets the answer, with the header below on a chosen reader.
		ctx, cancel := context.WithTimeout(r.Context(), t.budget())
		defer cancel()
		res, err := t.Tools(ctx, r.PathValue("server"))
		if errors.Is(err, controller.ErrVersionRefused) {
			w.Header().Set(controller.VersionRefusedHeader, "true")
		}
		var chosen *chosenErr
		if errors.As(err, &chosen) {
			// An admin chose a reader for this server. The controller reads the fact from this header, which the vendor's text cannot push out
			// (the reason is cut). 503: the reader cannot be used (what to do is in the reason); 502: the vendor's read failed or ran out of time.
			w.Header().Set(readerChosenHeader, "true")
			switch {
			case errors.Is(err, ErrNoReader):
				writeJSON(w, http.StatusServiceUnavailable, map[string]string{"reason": "the account chosen to read this server's tools could not be used: its access could not be renewed in time, its connection is broken or was made again, the account is offboarded, or the server URL changed. The tools of the server stay hidden until a read succeeds. An admin may need to connect the account again and choose it as the reader again, or choose another reader, on the Servers page"})
			case errors.Is(err, errNotBound):
				writeJSON(w, http.StatusServiceUnavailable, map[string]string{"reason": "the server is not bound to its connection; an admin must set the app's server URL"})
			default:
				writeJSON(w, http.StatusBadGateway, map[string]string{"reason": cutReason(err.Error())})
			}
			return
		}
		switch {
		case errors.Is(err, ErrNoReader):
			writeJSON(w, http.StatusNotFound, map[string]string{"reason": "no reader"})
		case errors.Is(err, errNoServer):
			writeJSON(w, http.StatusNotFound, map[string]string{"reason": "no such server"})
		case errors.Is(err, errNotBound):
			writeJSON(w, http.StatusConflict, map[string]string{"reason": "server is not bound to its connection"})
		case err != nil:
			writeJSON(w, http.StatusBadGateway, map[string]string{"reason": cutReason(err.Error())})
		default:
			w.Header().Set("Content-Type", "application/json")
			enc := json.NewEncoder(w)
			enc.SetEscapeHTML(false) // each "<", ">" and "&" of a definition would be 6 bytes: the controller reads at most 4 MiB
			_ = enc.Encode(res)
		}
	})
	return mux
}

// writeConsentErr answers a failed SetReader/ClearReader: the admin's own mistakes as 404/409, the rest as 500.
func writeConsentErr(w http.ResponseWriter, err error) {
	var ce consentErr
	switch {
	case errors.Is(err, errNoServer):
		writeErr(w, http.StatusNotFound, err.Error())
	case errors.As(err, &ce), errors.Is(err, errNotBound), errors.Is(err, ErrNoReader):
		writeErr(w, http.StatusConflict, err.Error())
	default:
		serverErr(w, err)
	}
}
