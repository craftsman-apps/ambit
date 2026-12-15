package controller

import (
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"unicode/utf8"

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
	for _, a := range add {
		m, _ := a.(map[string]any)
		if expr, isString := m["expression"].(string); isString {
			if why := readsContent(expr); why != "" {
				changes = append(changes, baseChange{Key: attributeKey(m["name"]), Action: "refused", Reason: why})
				continue
			}
		}
		kept = append(kept, a)
	}
	if len(changes) > 0 {
		_ = unstructured.SetNestedSlice(spec, kept, "frontend", "accessLog", "attributes", "add")
	}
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

// celToken is one piece of a CEL expression, as far as the check needs it.
type celToken struct {
	kind byte // 'i' identifier, 's' string literal, 'e' string literal with an escape, '.', '[', ']', '(', ')', '?' or 'o' (anything else)
	text string
}

// scanCEL splits an expression into tokens. ok is false when it cannot (a string that does not end): the expression is then refused.
func scanCEL(expr string) (toks []celToken, ok bool) {
	isIdent := func(c byte) bool {
		return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
	}
	for i := 0; i < len(expr); {
		c := expr[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case c == '/' && i+1 < len(expr) && expr[i+1] == '/': // a comment to the end of the line: CEL drops it
			for i < len(expr) && expr[i] != '\n' {
				i++
			}
		case c == '"' || c == '\'':
			raw := len(toks) > 0 && toks[len(toks)-1].kind == 'i' && (toks[len(toks)-1].text == "r" || toks[len(toks)-1].text == "R") &&
				i > 0 && isIdent(expr[i-1])
			if raw {
				toks = toks[:len(toks)-1]
			}
			quote := string(c)
			if strings.HasPrefix(expr[i:], strings.Repeat(quote, 3)) {
				quote = strings.Repeat(quote, 3)
			}
			j := i + len(quote)
			var b strings.Builder
			kind := byte('s')
			for ; ; j++ {
				if j >= len(expr) {
					return nil, false
				}
				if strings.HasPrefix(expr[j:], quote) {
					break
				}
				if expr[j] == '\\' && !raw && j+1 < len(expr) {
					j++
					kind = 'e' // an escape (\x62 is b): the text is not the value, so it is never taken as a fixed name
				}
				b.WriteByte(expr[j])
			}
			toks = append(toks, celToken{kind, b.String()})
			i = j + len(quote)
		case c == '`': // a quoted identifier
			j := strings.IndexByte(expr[i+1:], '`')
			if j < 0 {
				return nil, false
			}
			toks = append(toks, celToken{'i', expr[i+1 : i+1+j]})
			i += j + 2
		case c >= '0' && c <= '9': // a number: digits, a dot and letters belong to it
			j := i
			for j < len(expr) && (isIdent(expr[j]) || expr[j] == '.' && j+1 < len(expr) && expr[j+1] >= '0' && expr[j+1] <= '9') {
				j++
			}
			toks = append(toks, celToken{'o', expr[i:j]})
			i = j
		case isIdent(c):
			j := i
			for j < len(expr) && isIdent(expr[j]) {
				j++
			}
			toks = append(toks, celToken{'i', expr[i:j]})
			i = j
		case strings.IndexByte(".[]()?", c) >= 0:
			toks = append(toks, celToken{c, string(c)})
			i++
		default:
			toks = append(toks, celToken{'o', string(c)})
			i++
		}
	}
	return toks, true
}

// readsContent says why an expression may not be an attribute of the access log: what it reads of contentPaths, or that it cannot be
// checked. "" means it reads none. It follows every chain of selections from an identifier (a.b, a["b"], a.?b), the way agentgateway reads
// them; an index that is not a string literal (llm[x]) on an object that holds content is refused as well.
func readsContent(expr string) string {
	toks, ok := scanCEL(expr)
	if !ok {
		return "the expression cannot be read: a string does not end"
	}
	for i := 0; i+1 < len(toks); i++ { // also as a method (x.variables()): the evaluator resolves a method call to a global function
		if toks[i].kind == 'i' && toks[i].text == "variables" && toks[i+1].kind == '(' {
			return "it calls variables(), which reads every attribute of the call"
		}
	}
	for i := 0; i < len(toks); i++ {
		if toks[i].kind != 'i' || i > 0 && toks[i-1].kind == '.' || i > 1 && toks[i-1].kind == '?' && toks[i-2].kind == '.' {
			continue // a field of something (a.b, a.?b), not an object of the context
		}
		segs := []string{toks[i].text}
		j, dynamic := i+1, false
	chain:
		for j < len(toks) {
			k := j
			switch toks[k].kind {
			case '.':
				k++
				if k < len(toks) && toks[k].kind == '?' {
					k++
				}
				if k >= len(toks) || toks[k].kind != 'i' {
					break chain
				}
				segs = append(segs, toks[k].text)
				j = k + 1
			case '[':
				k++
				if k < len(toks) && toks[k].kind == '?' {
					k++
				}
				if k+1 < len(toks) && toks[k].kind == 's' && toks[k+1].kind == ']' {
					segs = append(segs, toks[k].text)
					j = k + 2
					continue
				}
				dynamic = true
				break chain
			default:
				break chain
			}
		}
		for _, f := range contentPaths {
			if hasPrefix(segs, f) {
				return "it reads " + strings.Join(f, ".")
			}
			// The chain ends on an object that holds content: the whole object is read (has(llm.x) tests one field and is not this).
			if len(segs) < len(f) && hasPrefix(f, segs) && !presenceTest(toks, i, j) {
				return "it reads the whole object " + strings.Join(segs, ".") + ", which holds " + strings.Join(f, ".")
			}
			if dynamic && len(segs) < len(f) && hasPrefix(f, segs) {
				return "it reads " + strings.Join(segs, ".") + " by an index that is not a fixed name"
			}
		}
		i = j - 1
	}
	return ""
}

func hasPrefix(s, prefix []string) bool {
	if len(s) < len(prefix) {
		return false
	}
	for i := range prefix {
		if s[i] != prefix[i] {
			return false
		}
	}
	return true
}

// presenceTest is true for has(<chain>): the tokens [from, to) are the whole chain, and it stands alone inside the call.
func presenceTest(toks []celToken, from, to int) bool {
	return from >= 2 && to < len(toks) && toks[from-2].kind == 'i' && toks[from-2].text == "has" && toks[from-1].kind == '(' && toks[to].kind == ')'
}
