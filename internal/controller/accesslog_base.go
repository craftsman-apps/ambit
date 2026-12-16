package controller

import (
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/google/cel-go/common"
	"github.com/google/cel-go/common/ast"
	"github.com/google/cel-go/common/operators"
	"github.com/google/cel-go/common/types"
	"github.com/google/cel-go/parser"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// What the controller takes from the access-log base (ConfigMap ambit-access-log-base) and what it does not take as it is (#898).
// The base is the chart's, but the ConfigMap can be edited by hand, and the access-log rows are not under the controls of the capture
// windows: so the controller writes the collector target itself and refuses the attributes that would put the content of a call into
// the access log.

const (
	// collectorService and collectorPort are the Service that the chart renders for the OTLP collector
	// (charts/ambit/templates/evidence/collector.yaml, Service ambit-otel-collector, port otlp 4317). It is fixed, so the controller
	// writes frontend.accessLog.otlp.backendRef itself and does not read it from the base.
	collectorService = "ambit-otel-collector"
	collectorPort    = int64(4317)
	// BaseChangesAnnotation is on each access-log policy that was written from a base that the controller did not take as it is: it
	// names the keys and what was done with each (refused, replaced or ignored). The policy has no annotation when the base was taken as it is.
	BaseChangesAnnotation = "ambitproject.dev/access-log-base-changes"
)

// contentPathsVersion is the agentgateway version contentPaths was read from. A test fails when the chart pins another one: read schema/cel.md
// of the new version again, change contentPaths if it needs it, then change this value.
const contentPathsVersion = "v1.8.1"

// contentPaths are the attributes of agentgateway's CEL context that hold the content of a call: what a person typed, what a model or a
// tool answered, and the bodies they were in. An attribute of the access log (frontend.accessLog.attributes.add) may not read them, and
// may not read a whole object that holds one of them (llm, mcp, mcp.tool, request, response).
//
// The function variables() returns every attribute as one value, so it is refused as well (readsContent).
//
// Read from agentgateway v1.8.1 (schema/cel.md, the CEL context schema at tag v1.8.1, the version that charts/ambit/Chart.yaml pins; see contentPathsVersion). The
// attributes that say how a call went (llm.requestModel, the token counts, mcp.tool.name, mcp.tool.target, request.headers, ...) are not
// content and stay allowed. Read the list again when the agentgateway version changes (make verify-upgrade COMPONENT=agentgateway).
var contentPaths = [][]string{
	{"request", "body"}, {"request", "bodyPrefix"}, {"response", "body"}, {"response", "bodyPrefix"},
	{"llm", "prompt"}, {"llm", "completion"}, {"llm", "toolCalls"}, {"llmRequest"},
	{"mcp", "tool", "arguments"}, {"mcp", "tool", "result"}, {"mcp", "tool", "error"},
	{"mcp", "toolsList"}, {"mcp", "promptsList"}, {"mcp", "resourcesList"}, {"mcp", "resourceTemplatesList"},
	{"mcp", "params"}, {"mcp", "result"},
	{"callout"}, // the answer of a policy callout
}

// baseChange is one thing the controller did not take over from the base as it is.
type baseChange struct {
	Key    string // the path in the policy's spec: "frontend.accessLog.otlp.backendRef"
	Action string // "refused" (an attribute left out of the policy), "replaced" (the controller's own value) or "ignored" (a key it does not own)
	Reason string // for "refused": what the expression reads
}

func (c baseChange) String() string {
	if c.Reason != "" {
		return fmt.Sprintf("%s: %s (%s)", c.Key, c.Action, c.Reason)
	}
	return c.Key + ": " + c.Action
}

// attributeKey names an attribute of the base by its name, shortened: the name is text of the ConfigMap.
func attributeKey(name any) string {
	s, _ := name.(string)
	if utf8.RuneCountInString(s) > 60 {
		s = string([]rune(s)[:60]) + "..."
	}
	return "frontend.accessLog.attributes.add[" + strconv.Quote(s) + "]"
}

// refuseContentAttributes removes from the policy's attributes.add every attribute whose expression reads the content of a call (or
// cannot be read), and returns what it removed. Nothing else is changed: the access log is evidence, and one attribute that is not
// allowed never takes the others (or the policy) away.
func refuseContentAttributes(spec map[string]any) []baseChange {
	add, ok, _ := unstructured.NestedSlice(spec, "frontend", "accessLog", "attributes", "add")
	if !ok {
		return nil
	}
	var changes []baseChange
	kept := make([]any, 0, len(add))
	for i, a := range add {
		m, isMap := a.(map[string]any)
		name, nameIsString := m["name"].(string)
		expr, isString := m["expression"].(string)
		why := ""
		switch {
		case !isMap:
			why = "the entry is not a map"
		case !nameIsString || name == "" || utf8.RuneCountInString(name) > 256: // the CRD refuses the whole policy for these
			why = "the name is not a text of 1 to 256 characters"
		case !isString || expr == "" || utf8.RuneCountInString(expr) > 16384:
			why = "the expression is not a text of 1 to 16384 characters"
		default:
			why = readsContent(expr)
		}
		if why != "" {
			key := "frontend.accessLog.attributes.add[" + strconv.Itoa(i) + "]"
			if isMap {
				key = attributeKey(m["name"])
			}
			changes = append(changes, baseChange{Key: key, Action: "refused", Reason: why})
			continue
		}
		kept = append(kept, a)
	}
	if len(changes) > 0 {
		_ = unstructured.SetNestedSlice(spec, kept, "frontend", "accessLog", "attributes", "add")
	}
	return changes
}

// privateGateway is the Gateway of the private traffic that ambit-access-log is aimed at (the chart's Gateway; the same default as the
// activation gate and the capture block). The controller writes targetRefs itself: a base that names another Gateway would leave this one
// without an access log.
const privateGateway = "ambit"

// setGatewayTarget writes targetRefs from the controller's own Gateway name and returns the change when the base said something else.
func setGatewayTarget(spec map[string]any) []baseChange {
	want := []any{map[string]any{"group": "gateway.networking.k8s.io", "kind": "Gateway", "name": privateGateway}}
	var changes []baseChange
	if have, present := spec["targetRefs"]; present && !sameJSON(have, want) {
		changes = append(changes, baseChange{Key: "targetRefs", Action: "replaced"})
	}
	spec["targetRefs"] = want
	return changes
}

// setCollectorTarget writes otlp.backendRef from the controller's own values and returns the change when the base said something else.
func setCollectorTarget(spec map[string]any) []baseChange {
	const key = "frontend.accessLog.otlp.backendRef"
	want := map[string]any{"name": collectorService, "port": collectorPort}
	otlp, _, _ := unstructured.NestedMap(spec, "frontend", "accessLog", "otlp")
	if otlp == nil {
		otlp = map[string]any{}
	}
	var changes []baseChange
	if have, present := otlp["backendRef"]; present && !sameJSON(have, want) {
		changes = append(changes, baseChange{Key: key, Action: "replaced"})
	}
	otlp["backendRef"] = want
	// The collector's port 4317 speaks gRPC only: a base that says another protocol would send OTLP/HTTP to it and lose the export.
	if have, present := otlp["protocol"]; present && have != "GRPC" {
		changes = append(changes, baseChange{Key: "frontend.accessLog.otlp.protocol", Action: "replaced"})
	}
	otlp["protocol"] = "GRPC"
	_ = unstructured.SetNestedMap(spec, otlp, "frontend", "accessLog", "otlp")
	return changes
}

// sameJSON compares two YAML values by what they say (a port read as 4317 or 4317.0 is the same port).
func sameJSON(a, b any) bool {
	norm := func(v any) any {
		switch x := v.(type) {
		case int:
			return float64(x)
		case int32:
			return float64(x)
		case int64:
			return float64(x)
		}
		return v
	}
	am, aok := a.(map[string]any)
	bm, bok := b.(map[string]any)
	if aok && bok {
		if len(am) != len(bm) {
			return false
		}
		for k, v := range am {
			w, ok := bm[k]
			if !ok || !sameJSON(v, w) {
				return false
			}
		}
		return true
	}
	return reflect.DeepEqual(norm(a), norm(b))
}

// anyName stands in a chain for an index that is not a constant string (no name of a field or a header holds a NUL).
const anyName = "\x00*"

var celParser = sync.OnceValues(func() (*parser.Parser, error) {
	return parser.NewParser(parser.Macros(parser.AllMacros...), parser.EnableOptionalSyntax(true), parser.EnableIdentEscapeSyntax(true))
})

// credentialPaths are the attributes of the CEL context that hold a credential: what the gateway sends to a backend (the key of a
// provider), and the headers of the connection. Like contentPaths, they may not be read, nor the object that holds one (#984).
var credentialPaths = [][]string{{"upstreamCalls"}, {"source", "connectHeaders"}}

// headerObjects hold the headers of a call. As a whole they are refused (they hold the credentials of the caller); one header is read by
// a constant name that is not in secretHeaders.
var headerObjects = [][]string{{"request", "headers"}, {"response", "headers"}}

var secretHeaders = map[string]bool{"authorization": true, "proxy-authorization": true, "cookie": true, "set-cookie": true, "x-api-key": true}

// boundedHeaders are the credential headers that the chart's own attributes read to tell an Ambit key from a token and to name the key
// (its first 10 characters). They may be tested or cut short, and nothing else (see boundedUse).
var boundedHeaders = map[string]bool{"authorization": true, "x-api-key": true}

// keyPrefixLength is the longest part of a credential header that an attribute may read.
const keyPrefixLength = 10

// guardrailFields are the only fields of an element of guardrails that may be read: the others hold the text of a webhook.
var guardrailFields = map[string]bool{"phase": true, "guard": true, "action": true}

// readsContent says why an expression may not be an attribute of the access log: what it reads of contentPaths and credentialPaths, or
// that it is not valid CEL. "" means it reads none. The expression is parsed as agentgateway parses it (the same CEL grammar), and the
// tree is walked: for each identifier the chain of field selections and constant-string indexes above it is the attribute that is read.
func readsContent(expr string) (why string) {
	defer func() {
		if recover() != nil {
			why = "it is not valid CEL"
		}
	}()
	p, err := celParser()
	if err != nil {
		return "the CEL parser cannot start: " + err.Error()
	}
	parsed, errs := p.Parse(common.NewTextSource(expr))
	if parsed == nil || len(errs.GetErrors()) > 0 {
		return "it is not valid CEL"
	}
	w := &celWalker{}
	w.visit(parsed.Expr(), false)
	return w.why
}

type celWalker struct {
	why     string
	aliases map[string]bool // iteration variables over guardrails: the elements of guardrails
}

func (w *celWalker) refuse(why string) {
	if w.why == "" {
		w.why = why
	}
}

// chain returns the attribute that e reads when e is an identifier with selections and indexes above it (a.b, a.?b, a["b"], a[?"b"]):
// the names in order, anyName for an index that is not a constant string. extra are the index expressions, which are read as values.
// presence is true for has(<chain>).
func (w *celWalker) chain(e ast.Expr) (segs []string, extra []ast.Expr, presence, ok bool) {
	switch e.Kind() {
	case ast.IdentKind:
		return []string{strings.TrimPrefix(e.AsIdent(), ".")}, nil, false, true
	case ast.SelectKind:
		sel := e.AsSelect()
		segs, extra, _, ok = w.chain(sel.Operand())
		if !ok {
			return nil, nil, false, false
		}
		return append(segs, sel.FieldName()), extra, sel.IsTestOnly(), true
	case ast.CallKind:
		c := e.AsCall()
		if c.IsMemberFunction() || len(c.Args()) != 2 {
			return nil, nil, false, false
		}
		switch c.FunctionName() {
		case operators.OptSelect, operators.Index, operators.OptIndex:
			segs, extra, _, ok = w.chain(c.Args()[0])
			if !ok {
				return nil, nil, false, false
			}
			idx := c.Args()[1]
			if idx.Kind() == ast.LiteralKind {
				if name, isString := idx.AsLiteral().(types.String); isString {
					return append(segs, string(name)), extra, false, true
				}
			}
			return append(segs, anyName), append(extra, idx), false, true
		}
	}
	return nil, nil, false, false
}

// judge refuses a chain that reads content or a credential, or the whole object that holds one. presence (has(<chain>)) may name an
// object that holds one, because it reads nothing of it.
func (w *celWalker) judge(segs []string, presence, bounded bool) {
	root := segs[0]
	if w.aliases[root] {
		if len(segs) != 2 || !guardrailFields[segs[1]] {
			w.refuse("it reads a guardrail other than its phase, guard and action")
		}
		return
	}
	if root == "guardrails" {
		w.refuse("it reads guardrails other than by phase, guard and action (the other fields hold the text of a webhook)")
		return
	}
	for _, set := range []struct {
		paths [][]string
		what  string // after the path: what it is
	}{{contentPaths, ""}, {credentialPaths, ", a credential"}} {
		for _, path := range set.paths {
			n := min(len(segs), len(path))
			match := true
			for i := 0; i < n && match; i++ {
				match = segs[i] == anyName || segs[i] == path[i]
			}
			switch {
			case !match:
			case len(segs) >= len(path):
				w.refuse("it reads " + strings.Join(path, ".") + set.what)
			case !presence:
				w.refuse("it uses the whole object " + strings.Join(segs, ".") + ", which holds content or a credential")
			}
		}
	}
	for _, path := range headerObjects {
		if len(segs) < 2 || segs[0] != path[0] || segs[1] != path[1] {
			continue
		}
		switch {
		case len(segs) == 2 && !presence:
			w.refuse("it uses all the " + path[0] + " headers, which hold credentials")
		case len(segs) >= 3 && segs[2] == anyName:
			w.refuse("it reads a header by a name that is not a constant")
		case len(segs) >= 3 && secretHeaders[strings.ToLower(segs[2])] && !(bounded && boundedHeaders[strings.ToLower(segs[2])]):
			w.refuse("it reads a header that holds a credential: " + strings.ToLower(segs[2]))
		}
	}
}

// boundedUse reads a call whose operand may be a credential header (boundedHeaders) that is only tested or cut short, and says whether
// it did. The operand of these calls is read as bounded: the header may be the operand itself, or a value that is chosen (a ternary) or
// changed by replace() with constant strings, because the chart's attributes write it that way. These are all the uses there are:
//   - "name" in request.headers (a test that a header is there; the constant string is the name),
//   - x.startsWith("constant"), size(x), x.size(), type(x),
//   - x.substring(0, n) with integer constants and n of keyPrefixLength at most.
//
// Any other use of such a header is refused (judge): as a value, as an argument, in a comprehension, concatenated, or by a computed index.
func (w *celWalker) boundedUse(c ast.CallExpr, bounded bool) bool {
	args := c.Args()
	isString := func(e ast.Expr) bool { _, ok := e.AsLiteral().(types.String); return e.Kind() == ast.LiteralKind && ok }
	isText := func(e ast.Expr, want string) bool {
		v, ok := e.AsLiteral().(types.String)
		return e.Kind() == ast.LiteralKind && ok && string(v) == want
	}
	isInt := func(e ast.Expr) (int64, bool) {
		n, ok := e.AsLiteral().(types.Int)
		return int64(n), e.Kind() == ast.LiteralKind && ok
	}
	switch name := c.FunctionName(); {
	case name == operators.In && len(args) == 2 && isString(args[0]):
		if segs, _, _, ok := w.chain(args[1]); ok && len(segs) == 2 && slices.ContainsFunc(headerObjects, func(h []string) bool { return h[0] == segs[0] && h[1] == segs[1] }) {
			return true // the test reads no value
		}
	case name == operators.Conditional && len(args) == 3 && bounded:
		w.visit(args[0], false)
		w.visit(args[1], true)
		w.visit(args[2], true)
		return true
	case name == "replace" && c.IsMemberFunction() && len(args) == 2 && isText(args[0], "Bearer ") && isText(args[1], "") && bounded:
		w.visit(c.Target(), true)
		return true
	case name == "startsWith" && c.IsMemberFunction() && len(args) == 1 && isString(args[0]):
		w.visit(c.Target(), true)
		return true
	case name == "size" && c.IsMemberFunction() && len(args) == 0:
		w.visit(c.Target(), true)
		return true
	case (name == "size" || name == "type") && !c.IsMemberFunction() && len(args) == 1:
		w.visit(args[0], true)
		return true
	case name == "substring" && c.IsMemberFunction() && len(args) == 2:
		if from, ok := isInt(args[0]); ok && from == 0 {
			if to, ok := isInt(args[1]); ok && to >= 0 && to <= keyPrefixLength {
				w.visit(c.Target(), true)
				return true
			}
		}
	}
	return false
}

// visit reads e as a value. bounded is true when e is the operand of a use that may read a credential header (boundedUse).
func (w *celWalker) visit(e ast.Expr, bounded bool) {
	if w.why != "" {
		return
	}
	if segs, extra, presence, ok := w.chain(e); ok {
		w.judge(segs, presence, bounded)
		for _, x := range extra {
			w.visit(x, false)
		}
		return
	}
	switch e.Kind() {
	case ast.SelectKind:
		w.visit(e.AsSelect().Operand(), false)
	case ast.CallKind:
		c := e.AsCall()
		// Both are refused also as a method (x.variables()): a method call resolves to a function of the same name. A global function
		// is compared without one leading dot (.variables(): the root-scope form, as for identifiers).
		fn := c.FunctionName()
		if !c.IsMemberFunction() {
			fn = strings.TrimPrefix(fn, ".")
		}
		switch fn {
		case "variables":
			w.refuse("it calls variables(), which reads every attribute of the call")
		case "unredacted":
			w.refuse("it calls unredacted(), which shows a value that the gateway hides")
		}
		if w.boundedUse(c, bounded) {
			return
		}
		if c.IsMemberFunction() {
			w.visit(c.Target(), false)
		}
		for _, a := range c.Args() {
			w.visit(a, false)
		}
	case ast.ListKind:
		for _, x := range e.AsList().Elements() {
			w.visit(x, false)
		}
	case ast.MapKind:
		for _, en := range e.AsMap().Entries() {
			m := en.AsMapEntry()
			w.visit(m.Key(), false)
			w.visit(m.Value(), false)
		}
	case ast.StructKind:
		for _, f := range e.AsStruct().Fields() {
			w.visit(f.AsStructField().Value(), false)
		}
	case ast.ComprehensionKind:
		c := e.AsComprehension()
		var added []string
		if segs, _, presence, ok := w.chain(c.IterRange()); ok && !presence && len(segs) == 1 && segs[0] == "guardrails" {
			// guardrails.map(g, g.phase) and the like: g is an element, and only its allowed fields may be read.
			if w.aliases == nil {
				w.aliases = map[string]bool{}
			}
			for _, v := range []string{c.IterVar(), c.IterVar2()} {
				if v != "" && !w.aliases[v] {
					w.aliases[v] = true
					added = append(added, v)
				}
			}
		} else {
			w.visit(c.IterRange(), false)
		}
		w.visit(c.AccuInit(), false)
		w.visit(c.LoopCondition(), false)
		w.visit(c.LoopStep(), false)
		w.visit(c.Result(), false)
		for _, v := range added {
			delete(w.aliases, v)
		}
	}
}
