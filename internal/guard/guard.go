// Package guard is ambit-guard: an agentgateway ExtMcp processor (MCP guardrails) that
//   - hides and refuses tools whose definition changed since an admin approved it (journey A6), and
//   - masks personal data in tool results before a model sees them (journey U6).
//
// The gateway calls it with FailClosed, so if the guard is down, tool calls fail instead of passing
// unchecked definitions or unmasked data.
package guard

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/craftsman-apps/ambit/internal/controller"
	"github.com/craftsman-apps/ambit/internal/extmcp"
	"github.com/craftsman-apps/ambit/internal/identity"
	"github.com/craftsman-apps/ambit/internal/jsonwalk"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/structpb"
	"k8s.io/apimachinery/pkg/types"
)

// maxMessage is the largest gRPC message the guard accepts and sends. agentgateway buffers MCP bodies up
// to 32 MiB, and grpc-go's default receive limit is 4 MiB, which would refuse a larger tool result before
// it is checked (the gateway then fails the call: FailClosed).
const maxMessage = 32 << 20

// ServerOptions are the gRPC server options of ambit-guard.
func ServerOptions() []grpc.ServerOption {
	return []grpc.ServerOption{grpc.MaxRecvMsgSize(maxMessage), grpc.MaxSendMsgSize(maxMessage), grpc.UnaryInterceptor(recoverUnary)}
}

// ServerPins is what one Server object says about its tools, taken from one read of it.
type ServerPins struct {
	UID        types.UID // "" when the Server cannot be read
	Connection string    // spec.connection: the server can send each person other definitions
	Generation int64
	// Approved and Current are the approved fingerprints and the ones the controller last read.
	Approved, Current map[string]string
	ReadAt            time.Time // when that read began; zero when the Server does not say
	// Pinned is false only for a per-person server without pins (no admin has read its tools): nothing is hidden.
	Pinned bool
}

// Pins reports the pins of a server's tools. A shared server without pins, or one that cannot be read, is pinned with
// nothing approved.
type Pins interface {
	Pins(ctx context.Context, server string) ServerPins
}

// Masker replaces personal data in text.
type Masker interface {
	Mask(ctx context.Context, text string) (masked string, found int, err error)
}

// BatchMasker masks many texts in one go. A Masker that also has this (Presidio) is called once per
// result instead of once per string.
type BatchMasker interface {
	MaskAll(ctx context.Context, texts []string) (masked []string, found int, err error)
}

type Guard struct {
	extmcp.UnimplementedExtMcpServer
	Pins   Pins
	Masker Masker
	// Rules, when set, enforces argument limits from access rules (requirement 8). The caller's groups
	// come from the gateway's metadata ("groups", from the verified token), never from the client.
	Rules Rules
	// Compression, when set, compresses the text of tool results of servers that opted in (see compress.go).
	// It runs before masking, so the masker always has the last word.
	Compression CompressionSource
	// Records, when set, receives one record per compressed text (server, type, sizes, the caller's groups; no
	// content, no email). It feeds the Savings page. Delivery is best effort and never fails a call.
	Records RecordSink
	// Injection, when set, looks for prompt-injection text in a result after masking (injection.go).
	Injection *Injector

	seen seenTools // what tool lists showed, see seen.go
}

func pass() *extmcp.McpRequestResult {
	return &extmcp.McpRequestResult{Result: &extmcp.McpRequestResult_Pass{Pass: &extmcp.Pass{}}}
}

// withholdErrorCode is the error code of a withheld result. A result that the injection guard refused (a rule matched, too many
// matches, hidden characters it cannot remove) is a policy decision: PERMISSION_DENIED makes agentgateway log it like a refused
// request (the error text "mcpGuardrails rejected: ...", #565), so Audit, Usage and the Overview count it as refused. A result
// that could not be checked (not an object, masking failed, colliding keys, the webhook failed) is a failure: UNKNOWN.
func withholdErrorCode(reason string) extmcp.AuthorizationError_Code {
	switch reason {
	case WithheldInjectionRejected, WithheldInjectionTooMany, WithheldHiddenCharacters, WithheldUnchecked:
		return extmcp.AuthorizationError_PERMISSION_DENIED
	}
	return extmcp.AuthorizationError_UNKNOWN
}

func deny(reason string) *extmcp.McpRequestResult {
	return &extmcp.McpRequestResult{Result: &extmcp.McpRequestResult_Error{Error: &extmcp.AuthorizationError{
		Code: extmcp.AuthorizationError_PERMISSION_DENIED, Reason: reason}}}
}

// taskRefusal is the answer to a tools/call that carries the task parameter. No default server supports MCP tasks
// yet, and the guard does not see task results or task notifications. Until it does, such a call is refused before
// any other guard check (issue 941). PERMISSION_DENIED makes the gateway record it like every other guard refusal.
const taskRefusal = "MCP tasks are not supported by this gateway yet; call the tool without the task parameter."

// uncheckedCall refuses a tool call, and withholds a result, that carries parts the guard does not check: a call with
// inputResponses or requestState, and a result whose resultType is not "complete". PERMISSION_DENIED, as for tasks.
const uncheckedCall = "Ambit cannot check this kind of tool call"

// deferTool passes a tool name the guard will not pass to the server (an unknown name or a pin failure that no
// AccessRule allows anyway) to the gateway's access check with an empty name and no arguments, and sets the metadata
// the access policy checks (issues 949, 1088). marker is "1" for a name that does not exist (Audit reason
// unknown-name) and "rule" for a pin failure deferred because no rule grants the tool (Audit reason no-rule). It has
// no call ID: the call is refused.
func (g *Guard) deferTool(server, tool, marker string) *extmcp.McpRequestResult {
	slog.Warn("guard: tool name deferred to the access check", "server", server, "tool", tool)
	md, _ := structpb.NewStruct(map[string]any{"unknownTool": marker})
	return &extmcp.McpRequestResult{
		Result:   &extmcp.McpRequestResult_Mutated{Mutated: []byte(`{"name":"","arguments":{}}`)},
		Metadata: md,
	}
}

// grantAllowsTool reports whether one grant allows this caller to use the tool: the same applicability check
// CheckArguments uses (groups, users or allSignedIn, and the tool list; nil tools is the whole server).
func grantAllowsTool(g Grant, groups []string, email, tool string) bool {
	who := (g.AllSignedIn && !identity.IsService(email)) ||
		slices.ContainsFunc(g.Groups, func(x string) bool { return slices.Contains(groups, x) }) ||
		(email != "" && slices.Contains(g.Users, email))
	return who && (g.Tools == nil || slices.Contains(g.Tools, tool))
}

// noRuleGrantsTool reports whether no AccessRule grants the tool to the caller (issue 1088). The guard then leaves
// a pin refusal (changed, unapproved, once-approved or empty pins) to the gateway's access check, as for an unknown
// name. Tool coverage is checked before the caller's identity: when no grant even names the tool, or the rules are
// empty, no rule can grant it whatever the caller is, so it defers at once. When a grant covers the tool but the
// metadata its audience needs (groups, or email for named users and allSignedIn) is missing, or the rules cannot be
// read, it fails closed (false: the pin refusal stays), so the guard never defers when it cannot tell.
func (g *Guard) noRuleGrantsTool(ctx context.Context, req *extmcp.McpRequest, server, tool string) bool {
	if g.Rules == nil {
		return false
	}
	grants, err := g.Rules.Grants(ctx, server)
	if err != nil {
		return false
	}
	var covering []Grant
	for _, gr := range grants {
		if gr.Tools == nil || slices.Contains(gr.Tools, tool) {
			covering = append(covering, gr)
		}
	}
	if len(covering) == 0 {
		return true
	}
	groups, groupsOK := metadataStrings(req.MetadataContext, "groups")
	email, emailOK := metadataEmail(req.MetadataContext)
	needGroups := slices.ContainsFunc(covering, func(gr Grant) bool { return len(gr.Groups) > 0 })
	needEmail := slices.ContainsFunc(covering, func(gr Grant) bool { return len(gr.Users) > 0 || gr.AllSignedIn })
	if (needGroups && !groupsOK) || (needEmail && !emailOK) {
		return false
	}
	for _, gr := range covering {
		if grantAllowsTool(gr, groups, email, tool) {
			return false
		}
	}
	return true
}

// split returns the server and its own tool name for a (possibly prefixed) client-visible name.
func split(name string, services []string) (server, tool string) {
	for _, s := range services {
		if t, ok := strings.CutPrefix(name, s+"_"); ok {
			return s, t
		}
	}
	if len(services) == 1 {
		return services[0], name
	}
	return "", name
}

// CheckRequest refuses a call to a tool that is not approved in its current form, or whose arguments
// break a limit of the caller's access rules.
func (g *Guard) CheckRequest(ctx context.Context, req *extmcp.McpRequest) (*extmcp.McpRequestResult, error) {
	if req.Method != "tools/call" || req.McpRequest == nil {
		return pass(), nil
	}
	var p struct {
		Name           string          `json:"name"`
		Arguments      map[string]any  `json:"arguments"`
		Task           json.RawMessage `json:"task"`
		InputResponses json.RawMessage `json:"inputResponses"`
		RequestState   json.RawMessage `json:"requestState"`
	}
	dec := json.NewDecoder(bytes.NewReader(req.McpRequest))
	dec.UseNumber() // exact numbers for argument limits
	if err := dec.Decode(&p); err != nil {
		// No err in the line: a decoder's message can quote a character of the call.
		slog.Error("guard: tool call could not be read; call refused", "server", strings.Join(req.ServiceNames, ","))
		return deny("the tool call could not be read, so it was not checked"), nil
	}
	// A task parameter is refused before any other check: the guard does not cover task results or notifications yet.
	if p.Task != nil {
		slog.Warn("guard: refused tool call with the task parameter", "server", strings.Join(req.ServiceNames, ","))
		return deny(taskRefusal), nil
	}
	if p.InputResponses != nil || p.RequestState != nil {
		slog.Warn("guard: refused tool call with inputResponses or requestState", "server", strings.Join(req.ServiceNames, ","))
		return deny(uncheckedCall), nil
	}
	// For tools/call the gateway sends the one target server and the tool's own (unprefixed) name.
	server, tool := split(p.Name, req.ServiceNames)
	if len(req.ServiceNames) == 1 {
		server, tool = req.ServiceNames[0], p.Name
	}
	if p := g.Pins.Pins(ctx, server); p.Pinned {
		approved, current := p.Approved, p.Current
		_, inApproved := approved[tool]
		_, inCurrent := current[tool]
		// A name in neither map, when at least one map has tools, does not exist. Leave the refusal to the
		// gateway's access check (issue 949): it answers "unknown resource" like a denied tool. The guard
		// clears the name and arguments so a policy that misses the unknownTool metadata cannot call a tool.
		if !inApproved && !inCurrent && (len(approved) > 0 || len(current) > 0) {
			return g.deferTool(server, tool, "1"), nil
		}
		person := metadataPerson(req.MetadataContext)
		unknownPerson := p.Connection != "" && person == ""
		newer := g.seen.refuses(p, person, tool)
		if fp, ok := approved[tool]; !ok || current[tool] != fp || newer || unknownPerson {
			// A changed, unapproved, once-approved or empty-pins tool that no AccessRule grants to this caller is
			// refused by the gateway's access check instead of the pin text (issue 1088), so it gets the same answer
			// as a tool the caller may not use and the pin text does not tell an unauthorized caller that it exists.
			if g.noRuleGrantsTool(ctx, req, server, tool) {
				return g.deferTool(server, tool, "rule"), nil
			}
			slog.Warn("guard: refused unapproved tool", "server", server, "tool", tool)
			if unknownPerson {
				return deny(fmt.Sprintf("Ambit cannot tell which person is calling, so it cannot check tool %s on %s. A person signs in again or makes a new key; a service account cannot use a server with a connection", tool, server)), nil
			}
			if len(approved) == 0 {
				return deny(fmt.Sprintf("%s has no approved tool definitions (none read yet, the last read listed none, or the Server could not be read), so tool %s is refused", server, tool)), nil
			}
			if fp, ok := approved[tool]; ok && newer && current[tool] == fp {
				return deny(fmt.Sprintf("tool %s on %s changed since it was approved (a tool list showed another definition); if the Servers page shows no change, list the tools again later, otherwise an admin must approve it again", tool, server)), nil
			}
			return deny(fmt.Sprintf("tool %s on %s changed since it was approved; an admin must approve it again", tool, server)), nil
		}
	}
	if g.Rules != nil {
		grants, err := g.Rules.Grants(ctx, server)
		if err != nil {
			slog.Error("guard: cannot read access rules; call refused", "server", server, "err", err)
			return deny("the access rules could not be read, so the call was not checked"), nil
		}
		if Limited(grants) {
			groups, ok := metadataStrings(req.MetadataContext, "groups")
			if !ok {
				slog.Error("guard: no groups from the gateway; call refused", "server", server, "tool", tool)
				return deny("the caller's groups did not reach the guard, so argument limits could not be checked"), nil
			}
			email, present := metadataEmail(req.MetadataContext)
			if !present && slices.ContainsFunc(grants, func(x Grant) bool { return len(x.Users) > 0 && len(x.Arguments) > 0 }) {
				// Without it a listed user's limited grant would not apply, and the call would pass unchecked.
				slog.Error("guard: no email from the gateway; call refused", "server", server, "tool", tool)
				return deny("the caller's email did not reach the guard, so argument limits could not be checked"), nil
			}
			if reason := CheckArguments(grants, groups, email, tool, p.Arguments); reason != "" {
				slog.Info("guard: refused arguments", "server", server, "tool", tool, "reason", reason)
				return deny(reason), nil
			}
		}
	}
	// The call ID links this call's compression records to the gateway's access-log record of it (#203): agentgateway
	// keeps the metadata for the call and exposes it to CEL as mcpGuardrails.callId, in the guard policy's response
	// metadata and in the access log. The guard makes it here, every time; it never reads a callId from the request.
	r := pass()
	r.Metadata, _ = structpb.NewStruct(map[string]any{"callId": newCallID(), "tool": tool})
	return r, nil
}

// newCallID is "c_" and 128 random bits in hex.
func newCallID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // never fails (crypto/rand)
	return "c_" + hex.EncodeToString(b[:])
}

// metadataStrings reads a list of strings the gateway put in the metadata context: a list, or a JSON
// array or single value in a string (as a claim may arrive). ok is false when the key is missing or null.
func metadataStrings(ctx *structpb.Struct, key string) (out []string, ok bool) {
	v, found := ctx.GetFields()[key]
	if !found {
		return nil, false
	}
	switch x := v.GetKind().(type) {
	case *structpb.Value_ListValue:
		for _, e := range x.ListValue.Values {
			out = append(out, e.GetStringValue())
		}
		return out, true
	case *structpb.Value_StringValue:
		if json.Unmarshal([]byte(x.StringValue), &out) == nil {
			return out, true
		}
		return []string{x.StringValue}, true
	}
	return nil, false
}

// metadataEmail is the caller's canonical email from the gateway's metadata, or "" when it has none (an
// emailless JWT sends ""). present is false when the gateway sent no email at all (a policy older than users in
// access rules).
func metadataEmail(ctx *structpb.Struct) (email string, present bool) {
	v, present := ctx.GetFields()["email"]
	email, _ = identity.CanonicalEmail(v.GetStringValue())
	return email, present
}

func (g *Guard) CheckResponse(ctx context.Context, resp *extmcp.McpResponse) (*extmcp.McpResponseResult, error) {
	switch resp.Method {
	case "tools/list":
		return g.filterList(ctx, resp)
	case "tools/call", "resources/read", "prompts/get":
		return g.maskResult(ctx, resp)
	}
	return &extmcp.McpResponseResult{Result: &extmcp.McpResponseResult_Pass{Pass: &extmcp.Pass{}}}, nil
}

func passResp() *extmcp.McpResponseResult {
	return &extmcp.McpResponseResult{Result: &extmcp.McpResponseResult_Pass{Pass: &extmcp.Pass{}}}
}

// mutated encodes without HTML escaping, so masks read "<NATIONAL_ID>" rather than "\u003cNATIONAL_ID\u003e".
func mutated(v any) (*extmcp.McpResponseResult, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return &extmcp.McpResponseResult{Result: &extmcp.McpResponseResult_Mutated{Mutated: bytes.TrimSpace(buf.Bytes())}}, nil
}

// filterList drops every tool whose definition, as the server sends it now, is not the approved one.
// It checks the live response, so a changed description is hidden on the very next tools/list, and it remembers what
// it hid, so that CheckRequest refuses a call to it.
func (g *Guard) filterList(ctx context.Context, resp *extmcp.McpResponse) (*extmcp.McpResponseResult, error) {
	// A tool list that is not an object with a list of tools cannot be checked against the approved definitions, so it is
	// withheld, not passed: the client would otherwise get tools the guard never compared (fail closed, like masking).
	withhold := func() (*extmcp.McpResponseResult, error) {
		slog.Error("guard: tool list is not a JSON object with a list of tools; list withheld", "server", strings.Join(resp.ServiceNames, ","))
		return &extmcp.McpResponseResult{Result: &extmcp.McpResponseResult_Error{Error: &extmcp.AuthorizationError{
			Code: extmcp.AuthorizationError_UNKNOWN, Reason: "the tool list is not a JSON object with a list of tools, so it could not be checked and was withheld"}}}, nil
	}
	var result map[string]json.RawMessage
	if err := json.Unmarshal(resp.McpResponse, &result); err != nil || result == nil {
		return withhold()
	}
	if t, ok := result["resultType"]; ok && string(t) != `"complete"` {
		slog.Error("guard: tool list of a kind that is not checked; list withheld", "server", strings.Join(resp.ServiceNames, ","))
		return &extmcp.McpResponseResult{Result: &extmcp.McpResponseResult_Error{Error: &extmcp.AuthorizationError{
			Code: extmcp.AuthorizationError_UNKNOWN, Reason: "Ambit cannot check this kind of result"}}}, nil
	}
	var tools []map[string]json.RawMessage
	if err := json.Unmarshal(result["tools"], &tools); err != nil || bytes.Equal(bytes.TrimSpace(result["tools"]), []byte("null")) {
		return withhold()
	}
	// A name listed twice with different definitions has no definition that was approved: every entry of it is hidden (#675). Identical
	// entries count once.
	firstFP := map[string]string{}
	clash := map[string]bool{}
	count := map[string]int{}
	for _, t := range tools {
		var name string
		_ = json.Unmarshal(t["name"], &name)
		count[name]++
		fp := controller.Fingerprint(name, t)
		if first, ok := firstFP[name]; !ok {
			firstFP[name] = fp
		} else if first != fp {
			clash[name] = true
		}
	}
	keep := tools[:0:0]
	listed := map[string]bool{}
	person := metadataPerson(resp.MetadataContext)
	read := map[string]ServerPins{} // one read of each Server for the whole list
	pinsOf := func(server string) ServerPins {
		p, ok := read[server]
		if !ok {
			p = g.Pins.Pins(ctx, server)
			read[server] = p
		}
		return p
	}
	for _, t := range tools {
		var name, desc string
		_ = json.Unmarshal(t["name"], &name)
		_ = json.Unmarshal(t["description"], &desc)
		if clash[name] {
			slog.Warn("guard: hid a tool name that the server lists twice with different definitions", "tool", name)
			server, tool := split(name, resp.ServiceNames)
			if p := pinsOf(server); p.Pinned && p.UID != "" {
				g.seen.hide(server, p, person, tool, "")
			}
			continue
		}
		if listed[name] {
			continue
		}
		listed[name] = true
		server, tool := split(name, resp.ServiceNames)
		p := pinsOf(server)
		approved, current, pinned := p.Approved, p.Current, p.Pinned
		// A legacy approval (made before 0.5.0) is accepted until the controller moves it to the new fingerprint, which it does on its next
		// read of the server's tools if the legacy fingerprint still matches (issue 299). Only for a tool that has no title, output schema or
		// annotations beyond the defaults: the legacy approval did not cover those, so a tool with them waits for an approval (#676).
		fp, live := approved[tool], controller.Fingerprint(tool, t)
		legacyOK := fp == controller.LegacyFingerprint(tool, desc, t["inputSchema"]) && controller.DefaultsOnly(t)
		changed := fp != live && !legacyOK
		if pinned && p.UID != "" {
			if changed {
				g.seen.hide(server, p, person, tool, live)
			} else if count[name] == 1 {
				g.seen.shown(p, person, tool)
			}
		}
		if pinned && current[tool] == "" {
			// The controller did not list this name in its last read (it lists a name that has two definitions in no way), so a call to it
			// is refused: the list must not offer it either (a second page of the list can hold the other definition, #675).
			slog.Warn("guard: hid a tool that the controller did not list", "server", server, "tool", tool)
			continue
		}
		if pinned && changed {
			slog.Warn("guard: hid changed or unapproved tool", "server", server, "tool", tool)
			continue
		}
		keep = append(keep, t)
	}
	if len(keep) == len(tools) {
		return passResp(), nil
	}
	result["tools"], _ = json.Marshal(keep)
	return mutated(result)
}

// maskRoots are the parts of a result that hold content, per method: items are MCP content items (their type and
// mimeType are structure, not content), keys means object keys are masked too.
var maskRoots = map[string][]struct {
	key        string
	item, keys bool
}{
	// _meta is the result's own metadata (next to the content); its keys stay as they are (issue 374).
	"tools/call":     {{"content", true, false}, {"structuredContent", false, true}, {"_meta", false, false}},
	"resources/read": {{"contents", true, false}, {"_meta", false, false}},
	"prompts/get":    {{"messages", true, false}, {"description", false, false}, {"_meta", false, false}},
}

// resultRoots are the parts a result can have, per method; the first is the list that every such result has.
var resultRoots = map[string][]string{
	"tools/call":     {"content", "structuredContent", "isError", "resultType", "_meta"},
	"resources/read": {"contents", "resultType", "ttlMs", "cacheScope", "_meta"},
	"prompts/get":    {"messages", "description", "resultType", "_meta"},
}

// maskResult masks personal data in every text of a result: strings, numbers in decimal form (a masked number becomes the
// placeholder text), uri values, and the object keys of structuredContent. If masking fails the result is
// withheld: better a failed call than an unmasked national ID number in a model's context.
func (g *Guard) maskResult(ctx context.Context, resp *extmcp.McpResponse) (*extmcp.McpResponseResult, error) {
	what := "result"
	if resp.Method == "tools/call" {
		what = "tool result"
	}
	// code is the reason as a record names it (Withheld constants); the record is made at once: the call then ends with an error.
	withhold := func(code, reason string) (*extmcp.McpResponseResult, error) {
		g.recordWithheld(resp, code)
		return &extmcp.McpResponseResult{Result: &extmcp.McpResponseResult_Error{Error: &extmcp.AuthorizationError{
			Code: withholdErrorCode(code), Reason: "the " + what + " " + reason}}}, nil
	}
	// Numbers are exact when the result may hold a number of 16 digits or more (decodeResult, issue 360).
	result, err := decodeResult(resp.McpResponse)
	if err != nil {
		// A result must be an object; anything else (a list, a string, broken JSON) could hold text the walk below
		// would never see.
		slog.Error("guard: result is not a JSON object; result withheld", "server", strings.Join(resp.ServiceNames, ","), "method", resp.Method)
		return withhold(WithheldNotObject, "is not a JSON object, so it could not be checked for personal data and was withheld")
	}
	// Only an answer with the list that its method has is a result the guard can check.
	_, hasList := result[resultRoots[resp.Method][0]].([]any)
	if t, ok := result["resultType"]; (ok && t != "complete") || !hasList {
		slog.Warn("guard: result of a kind that is not checked; result withheld", "server", strings.Join(resp.ServiceNames, ","), "method", resp.Method)
		g.recordWithheld(resp, WithheldUnchecked)
		reason := uncheckedCall
		if resp.Method != "tools/call" {
			reason = "Ambit cannot check this kind of result"
		}
		return &extmcp.McpResponseResult{Result: &extmcp.McpResponseResult_Error{Error: &extmcp.AuthorizationError{
			Code: withholdErrorCode(WithheldUnchecked), Reason: reason}}}, nil
	}
	// Any other part is not checked, so it is not sent (the gateway drops it too, from a result that it can read).
	dropped := false
	for k := range result {
		if !slices.Contains(resultRoots[resp.Method], k) {
			delete(result, k)
			dropped = true
		}
	}
	// The decoded form is the only copy we need. Release the raw message now: a large result is held
	// several times over while it is masked and encoded again, and the guard has a small memory limit.
	resp.McpResponse = nil
	// The records of compressed texts are written only when the result is sent: a result that is withheld later (masking
	// failed, the injection guard refused it) saved nobody anything.
	var pendingRecords []func()
	compressed := resp.Method == "tools/call" && g.compressContent(ctx, resp.ServiceNames, resp.MetadataContext, result, &pendingRecords)
	var ws jsonwalk.Strings // the strings, numbers and keys to mask (the walk is shared with ambit-capture)
	for _, r := range maskRoots[resp.Method] {
		if v, ok := result[r.key]; ok {
			ws.Walk(v, func(s any) { result[r.key] = s }, r.item, r.keys)
		}
	}
	texts, keys, set, renames := ws.Texts, ws.Keys, ws.Set, ws.Renames
	all := append(texts, keys...)
	var hidden []string
	if g.Injection != nil {
		// Hidden characters come out before masking: they can split an email address or a rule's words in two.
		var over bool
		if all, hidden, over = g.Injection.StripHidden(all); over {
			g.reportInjection(resp, InjectionResult{Rules: hidden, Action: ActionRejected})
			return withhold(WithheldHiddenCharacters, "has more hidden characters than the prompt-injection check can remove, so it was withheld")
		}
	}
	masked, total, maskErr := g.maskTexts(ctx, all)
	if maskErr != nil {
		slog.Error("guard: masking failed; result withheld", "server", strings.Join(resp.ServiceNames, ","), "err", maskErr)
		return withhold(WithheldMaskingFailed, "could not be checked for personal data, so it was withheld")
	}
	changed := total > 0 || compressed || dropped || len(hidden) > 0
	var inj InjectionResult
	if g.Injection != nil {
		// After masking: a webhook never receives personal data.
		inj = g.Injection.Check(ctx, masked, hidden)
		if inj.Withhold != "" {
			g.reportInjection(resp, inj)
			return withhold(inj.WithholdCode, inj.Withhold)
		}
		if inj.Changed {
			masked, changed = inj.Texts, true
		}
	}
	sent := func() { // the result goes to the client
		for _, f := range pendingRecords {
			f()
		}
		g.reportInjection(resp, inj)
	}
	if !changed {
		sent() // also the findings of the audit mode, and a failed webhook
		return passResp(), nil
	}
	for i := range texts {
		set[i](masked[i]) // the unmasked text is dropped here
	}
	for i, rename := range renames {
		if !rename(masked[len(texts)+i]) {
			slog.Error("guard: two keys mask to the same text; result withheld", "server", strings.Join(resp.ServiceNames, ","))
			if inj.Action != "" {
				inj.Action = ActionRejected // the client gets no masked result
			}
			g.reportInjection(resp, inj)
			return withhold(WithheldKeysCollide, "has two keys that mask to the same text, so it was withheld")
		}
	}
	sent()
	if total > 0 {
		slog.Info("guard: masked personal data", "server", strings.Join(resp.ServiceNames, ","), "method", resp.Method, "count", total)
		g.recordMasking(resp, total)
	}
	return mutated(result)
}

// reportInjection counts and records the findings of the injection guard: the rule names, never the matched text.
func (g *Guard) reportInjection(resp *extmcp.McpResponse, r InjectionResult) {
	if g.Injection == nil {
		return
	}
	server := strings.Join(resp.ServiceNames, ",")
	if r.HookError != nil {
		injectionFindings.WithLabelValues(server, ActionError).Inc()
		slog.Error("guard: the prompt-injection webhook failed", "server", server, "err", r.HookError)
	}
	for _, rule := range r.Rules {
		injectionFindings.WithLabelValues(server, r.Action).Inc()
		g.recordInjection(resp.MetadataContext, InjectionRecord{Server: server, Mode: g.Injection.mode, Action: r.Action, Rule: rule})
	}
	if len(r.Rules) > 0 {
		slog.Warn("guard: prompt injection found in a result", "server", server, "method", resp.Method, "mode", g.Injection.mode, "action", r.Action, "rules", strings.Join(r.Rules, ","))
	}
}

func (g *Guard) maskTexts(ctx context.Context, texts []string) ([]string, int, error) {
	if b, ok := g.Masker.(BatchMasker); ok {
		return b.MaskAll(ctx, texts)
	}
	out, total := make([]string, len(texts)), 0
	for i, t := range texts {
		m, n, err := g.Masker.Mask(ctx, t)
		if err != nil {
			return nil, 0, err
		}
		out[i], total = m, total+n
	}
	return out, total, nil
}

// compressContent compresses content[].text of a result in place, for a server that opted in, and reports
// whether any text changed. Results with isError, non-text content and structuredContent (it must keep the
// tool's output schema) are not touched. A problem in a compressor never fails the call: the original text stays.
func (g *Guard) compressContent(ctx context.Context, services []string, meta *structpb.Struct, result map[string]any, pending *[]func()) bool {
	if g.Compression == nil || len(services) != 1 {
		return false
	}
	server := services[0]
	cfg := g.Compression.Compression(ctx, server)
	if cfg.Mode != ModeLossless && cfg.Mode != ModeShorten {
		return false
	}
	if isErr, _ := result["isError"].(bool); isErr {
		return false
	}
	items, _ := result["content"].([]any)
	presidio := g.hasPresidio()
	changed := false
	for part, it := range items {
		m, _ := it.(map[string]any)
		text, _ := m["text"].(string)
		if m == nil || m["type"] != "text" {
			continue
		}
		switch {
		case len(text) < cfg.MinBytes:
			compressResults.WithLabelValues(server, "unknown", outSmall).Inc()
			continue
		case len(text) > maxCompressBytes:
			compressResults.WithLabelValues(server, "unknown", outTooLarge).Inc()
			continue
		}
		start := time.Now()
		out, typ, omitted, outcome := compressText(ctx, text, cfg.Mode, presidio)
		compressSeconds.WithLabelValues(typ).Observe(time.Since(start).Seconds())
		compressResults.WithLabelValues(server, typ, outcome).Inc()
		if outcome != outCompressed {
			continue
		}
		compressBytesIn.WithLabelValues(server, typ).Add(float64(len(text)))
		compressBytesOut.WithLabelValues(server, typ).Add(float64(len(out)))
		compressOmitted.WithLabelValues(server, typ).Add(float64(omitted))
		slog.Info("guard: compressed tool result", "server", server, "type", typ, "mode", cfg.Mode, "bytes_in", len(text), "bytes_out", len(out), "omitted", omitted)
		rec := CompressionRecord{Server: server, Type: typ, Mode: cfg.Mode, Part: part, BytesIn: len(text), BytesOut: len(out), Omitted: omitted}
		*pending = append(*pending, func() { g.record(meta, rec) })
		m["text"], changed = out, true
	}
	return changed
}

// record hands one compressed text to the record sink, with the caller and the call from the gateway's metadata.
// Without the caller's groups there is no row to count it in, so it is dropped (and counted) rather than filed under
// a made-up group. recordEmail and keyId are absent with protection.compressionAudit.caller false.
func (g *Guard) record(meta *structpb.Struct, r CompressionRecord) {
	if g.Records == nil {
		return
	}
	groups, ok := metadataStrings(meta, "groups")
	if !ok {
		recordDropped.WithLabelValues(dropNoGroups).Inc()
		slog.Warn("guard: no groups from the gateway; compression record dropped", "server", r.Server)
		return
	}
	f := meta.GetFields()
	r.Groups, r.Email, r.KeyID = groups, f["recordEmail"].GetStringValue(), f["keyId"].GetStringValue()
	r.CallID, r.Tool = f["callId"].GetStringValue(), f["tool"].GetStringValue()
	g.Records.Record(r)
}

// recordInjection hands one finding to the record sink (when it takes injection records), with the caller and the call
// from the gateway's metadata. Unlike a compression record it is kept without groups: it is evidence, not a statistic.
func (g *Guard) recordInjection(meta *structpb.Struct, r InjectionRecord) {
	sink, ok := g.Records.(InjectionSink)
	if !ok {
		return
	}
	f := meta.GetFields()
	r.Groups, _ = metadataStrings(meta, "groups")
	r.Email, r.KeyID = f["recordEmail"].GetStringValue(), f["keyId"].GetStringValue()
	r.CallID, r.Tool = f["callId"].GetStringValue(), f["tool"].GetStringValue()
	sink.RecordInjection(r)
}

// recordMasking hands one masked result to the record sink (when it takes masking records), with the caller and the call from
// the gateway's metadata. Like an injection record it is kept without groups: it is evidence, not a statistic.
func (g *Guard) recordMasking(resp *extmcp.McpResponse, count int) {
	sink, ok := g.Records.(MaskingSink)
	if !ok {
		return
	}
	f := resp.MetadataContext.GetFields()
	r := MaskingRecord{Server: strings.Join(resp.ServiceNames, ","), Method: resp.Method, Count: count,
		Email: f["recordEmail"].GetStringValue(), KeyID: f["keyId"].GetStringValue(), CallID: f["callId"].GetStringValue(), Tool: f["tool"].GetStringValue()}
	r.Groups, _ = metadataStrings(resp.MetadataContext, "groups")
	sink.RecordMasking(r)
}

// recordWithheld hands one withheld result to the record sink (when it takes withheld records), like recordMasking.
func (g *Guard) recordWithheld(resp *extmcp.McpResponse, code string) {
	sink, ok := g.Records.(WithheldSink)
	if !ok {
		return
	}
	f := resp.MetadataContext.GetFields()
	r := WithheldRecord{Server: strings.Join(resp.ServiceNames, ","), Method: resp.Method, Reason: code,
		Email: f["recordEmail"].GetStringValue(), KeyID: f["keyId"].GetStringValue(), CallID: f["callId"].GetStringValue(), Tool: f["tool"].GetStringValue()}
	r.Groups, _ = metadataStrings(resp.MetadataContext, "groups")
	sink.RecordWithheld(r)
}

func (g *Guard) hasPresidio() bool {
	switch g.Masker.(type) {
	case BuiltinThenPresidio, *BuiltinThenPresidio:
		return true
	}
	return false
}
