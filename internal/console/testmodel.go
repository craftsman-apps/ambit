package console

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/controller"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// The test button of the model page (docs/maintainers/console-test-key.md, step 2): "Send test call". The console makes a test
// key for this one Model, waits until the gateway has loaded it with a probe that nothing counts, sends one small chat call,
// shows the answer in plain words, and deletes the key. The chat call is sent once and never repeated: a repeat would count
// against the person's and the group's per-minute limits.

const (
	testProbePath = "/v1/models?client_version=probe" // the Codex models route: the identity gate only, no model, no count
	testChatPath  = "/v1/chat/completions"
	testPrompt    = "Reply with the single word: ok"
	testMaxTokens = 32
)

// llmDo sends one request to the LLM route with the key in the x-api-key header. The body, when there is one, is JSON.
func (g *GatewayClient) llmDo(ctx context.Context, hc *http.Client, key *TestKey, method, path string, body any) (int, []byte, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		rd = bytes.NewReader(b)
	}
	ctx, cancel := context.WithTimeout(ctx, testLLMTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, g.base.String()+path, rd)
	if err != nil {
		return 0, nil, fmt.Errorf("the request could not be made")
	}
	req.Host = g.llmHost
	req.Header.Set("x-api-key", key.reveal())
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := send(hc, req)
	if err != nil {
		return 0, nil, errUnreachable(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, testMaxResponse))
	if err != nil { // the connection ended before the whole answer came: do not read half an answer as an answer
		return resp.StatusCode, nil, errors.New("the gateway cut off its reply")
	}
	return resp.StatusCode, data, nil
}

const testLLMTimeout = 60 * time.Second

// waitForKey repeats the probe while the gateway answers 403 (the key is not loaded yet), until the key is testWaitForKey old.
// Only the probe is repeated. It returns the last status.
func (g *GatewayClient) waitForKey(ctx context.Context, hc *http.Client, key *TestKey) (int, error) {
	start := time.Now()
	for {
		status, _, err := g.llmDo(ctx, hc, key, http.MethodGet, testProbePath, nil)
		if err != nil || status != http.StatusForbidden || time.Since(start) > testWaitForKey {
			return status, err
		}
		select {
		case <-ctx.Done():
			return status, ctx.Err()
		case <-time.After(testWaitStep):
		}
	}
}

// chatText returns the first line of the reply of an OpenAI-format answer and the text of an error body; both cleaned.
func chatText(data []byte) (reply, errText string) {
	var a struct {
		Choices []struct {
			Message struct {
				Content any `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Error any `json:"error"`
	}
	if json.Unmarshal(data, &a) != nil {
		return "", ""
	}
	if len(a.Choices) > 0 {
		if s, ok := a.Choices[0].Message.Content.(string); ok {
			reply = clean(s, testReplyLimit)
		}
	}
	switch e := a.Error.(type) {
	case string:
		errText = clean(e, testReplyLimit)
	case map[string]any:
		if m, ok := e["message"].(string); ok {
			errText = clean(m, testReplyLimit)
		}
	}
	return reply, errText
}

// runModelTest is the whole press against the gateway: the probe, then one chat call.
func (g *GatewayClient) runModelTest(ctx context.Context, key *TestKey, m *v1.Model, auditMode bool) TestResult {
	res := TestResult{Kind: "model", Outcome: "failed"}
	name := m.Name
	// One connection for the whole press: the gateway has several pods, and only the pod that answered the probe is known to have
	// loaded the key. The connection is closed when the press ends.
	hc := newHTTPClient(g.llmHost, true)
	defer hc.CloseIdleConnections()
	if status, err := g.waitForKey(ctx, hc, key); err != nil {
		res.Text = clean(err.Error(), testTextLimit)
		return res
	} else if status != http.StatusOK {
		res.Outcome, res.Text = "refused", "The gateway did not accept the test key. Wait a moment and try again. If it happens again, tell an administrator."
		return res
	}
	t0 := time.Now()
	status, data, err := g.llmDo(ctx, hc, key, http.MethodPost, testChatPath, map[string]any{
		"model": m.Spec.Model, "max_tokens": testMaxTokens,
		"messages": []map[string]string{{"role": "user", "content": testPrompt}},
	})
	if err != nil {
		res.Text = clean(err.Error(), testTextLimit)
		return res
	}
	reply, errText := chatText(data)
	switch {
	case status == http.StatusOK:
		res.Outcome = "answered"
		took := fmt.Sprintf("%.1f s", time.Since(t0).Seconds())
		if reply == "" {
			res.Text = name + " answered in " + took + " (the reply had no text). A test call may cost a few tokens."
		} else {
			res.Text = name + " answered in " + took + ": " + reply + ". A test call may cost a few tokens."
		}
		if auditMode {
			res.Text += " Audit-only mode is on: the gateway answers even when your rules would refuse. The Audit page shows what it would have done."
		}
	case (status == http.StatusForbidden || status == http.StatusUnauthorized) && !bytes.Contains(data, []byte("model_authorization_denied")):
		// Not the gateway's denial of a Model: the key is not loaded on the pod that got the call, or the identity check failed. The
		// call is not repeated (it could be billed if it were let through), and the text does not blame the person's rules.
		res.Outcome = "refused"
		res.Text = "The gateway did not accept the test key. Wait a moment and try again. If it happens again, tell an administrator."
	case status == http.StatusForbidden || status == http.StatusUnauthorized:
		res.Outcome = "refused"
		res.Text = "No access rule lets you use " + name + ". Add yourself or one of your groups to a rule. (A model with a price rule can also refuse a group that has a money budget; the Audit page shows why.)"
		if len(m.Spec.Fallback) > 0 {
			res.Text += " If the main model failed, its fallback may have refused the test key."
		}
	case status == http.StatusTooManyRequests:
		res.Outcome = "refused"
		res.Text = "Refused: a limit is reached" + withDetail(errText) + "."
		res.plain = "Refused: a limit is reached. Try again later, or ask an admin."
	default:
		res.Text = fmt.Sprintf("The provider failed (%d)%s.", status, withDetail(errText))
		res.plain = fmt.Sprintf("The provider failed (%d). Try again later, or ask an admin.", status)
	}
	return res
}

func withDetail(s string) string {
	if s == "" {
		return ""
	}
	return ": " + s
}

func (c *Catalog) registerTestModel(mux *http.ServeMux, allow func(string, func(http.ResponseWriter, *http.Request, Session), ...string) http.HandlerFunc) {
	if c.TestCalls == nil || c.Keys == nil || c.TestCalls.Gateway.llmHC == nil {
		return
	}
	mux.HandleFunc("POST /api/test/model/{name}/call", allow("", c.testModel))
}

// testModel is Send test call. The body is empty or {}: the browser chooses nothing but the Model (in the path).
func (c *Catalog) testModel(w http.ResponseWriter, r *http.Request, s Session) {
	w.Header().Set("Cache-Control", "no-store")
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	dec.DisallowUnknownFields()
	var in struct{}
	if err := dec.Decode(&in); err != nil && err != io.EOF {
		writeErr(w, http.StatusBadRequest, `send {}`)
		return
	}
	var m v1.Model
	if err := c.Client.Get(r.Context(), client.ObjectKey{Namespace: c.Namespace, Name: r.PathValue("name")}, &m); err != nil {
		if apierrors.IsNotFound(err) {
			writeErr(w, http.StatusNotFound, "no such model")
			return
		}
		serverErr(w, err)
		return
	}
	if strings.Contains(m.Spec.Model, "*") {
		writeErr(w, http.StatusConflict, "This model is a pattern (a wildcard), so the console has no one model name to send. Use the test snippet.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), testPressLimit)
	defer cancel()
	key, err := c.Keys.CreateTest(ctx, s, TestKeySpec{Kind: "model", Object: m.Name, Scope: ScopeLLM, Targets: []string{"model:" + m.Name}})
	if err != nil {
		c.recordRefused(r.Context(), s, "model", m.Name, "call", "", err)
		keyErr(w, err)
		return
	}
	// Close runs also when the call panics: the key and its slot must not outlive the press.
	closed := false
	defer func() {
		if !closed {
			_ = key.Close(r.Context())
		}
	}()
	start := time.Now()
	res := c.TestCalls.Gateway.runModelTest(ctx, key, &m, c.accessModeNow(ctx) == "audit")
	res.MS, res.KeyID = time.Since(start).Milliseconds(), key.Key().ID
	res.forReader(s)
	closeErr := key.Close(r.Context())
	closed = true
	c.recordTest(r.Context(), s, "model", m.Name, "call", "", key.Key(), res, closeErr)
	writeJSON(w, http.StatusOK, res)
}

// accessModeNow is the access mode as the controller published it, else the install's setting.
func (c *Catalog) accessModeNow(ctx context.Context) string {
	var cm corev1.ConfigMap
	if err := c.Client.Get(ctx, client.ObjectKey{Namespace: c.Namespace, Name: controller.AccessModeConfigMap}, &cm); err == nil && cm.Data["mode"] != "" {
		return cm.Data["mode"]
	}
	return c.AccessMode
}
