package controller

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/craftsman-apps/ambit/internal/identity"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// The console test key (docs/maintainers/console-test-key.md). A test key may reach only the targets in its own list,
// and the console makes one only while the gateway is proven to enforce that.
const (
	// ConsoleTestContract is part of the rules version: adding or removing the clause changes the version, so the change
	// passes the activation gate, and a controller that does not know the clause publishes a version that no mark matches.
	ConsoleTestContract = "consoleTestClause:2"
	// ConsoleTestMCPKey is the data key of AccessModeConfigMap that holds the rules version for which every MCP access
	// policy carries the test-key clause. It is written only by publishMode, after agentgateway accepted the change, and
	// the console trusts it only while it equals the rules version published in the same ConfigMap.
	ConsoleTestMCPKey = "consoleTestMCP"
	// ConsoleTestLLMKey is the same for the model side: every model object, every router line and the LLM route carry the
	// clause or the refusal. A console that offers the model button needs this mark too.
	ConsoleTestLLMKey = "consoleTestLLM"
)

func isMCPAccessPolicy(o *unstructured.Unstructured) bool {
	return o.GetKind() == "AgentgatewayPolicy" && (o.GetName() == MCPBackendName+"-access" || o.GetName() == PublicMCPBackendName+"-access")
}

var consoleTestMCPSuffix = " && (" + identity.ConsoleTestMCPScope + ")"

// AddConsoleTestClause adds the test-key clause to every MCP access policy of the final object list. It runs last,
// after audit-only mode has rewritten the expressions, so that no mode removes it. Calling it twice changes nothing.
func AddConsoleTestClause(objs []*unstructured.Unstructured) {
	for _, o := range objs {
		if !isMCPAccessPolicy(o) {
			continue
		}
		path := []string{"spec", "backend", "mcp", "authorization", "policy", "matchExpressions"}
		e, _, _ := unstructured.NestedStringSlice(o.Object, path...)
		if len(e) != 1 || strings.HasSuffix(e[0], consoleTestMCPSuffix) {
			continue
		}
		_ = unstructured.SetNestedStringSlice(o.Object, []string{"(" + e[0] + ")" + consoleTestMCPSuffix}, path...)
	}
}

// ConsoleTestLiveMissing returns the MCP access policies of the list whose live object does not carry the clause: absent,
// not made by Ambit (applyAll leaves such an object alone, so the clause is not in force), or without the clause.
func ConsoleTestLiveMissing(ctx context.Context, live client.Reader, ns string, objs []*unstructured.Unstructured) []string {
	var missing []string
	for _, o := range objs {
		if !isMCPAccessPolicy(o) {
			continue
		}
		cur := &unstructured.Unstructured{}
		cur.SetGroupVersionKind(o.GroupVersionKind())
		if err := live.Get(ctx, client.ObjectKey{Namespace: ns, Name: o.GetName()}, cur); err != nil || !ownedByAmbit(cur) {
			missing = append(missing, o.GetName())
			continue
		}
		e, _, _ := unstructured.NestedStringSlice(cur.Object, "spec", "backend", "mcp", "authorization", "policy", "matchExpressions")
		if len(e) != 1 || !strings.HasSuffix(e[0], consoleTestMCPSuffix) {
			missing = append(missing, o.GetName())
		}
	}
	return missing
}

// ConsoleTestMCPMissing returns the MCP access policies of the list that do not carry the clause (the inventory check).
func ConsoleTestMCPMissing(objs []*unstructured.Unstructured) []string {
	var missing []string
	for _, o := range objs {
		if !isMCPAccessPolicy(o) {
			continue
		}
		e, _, _ := unstructured.NestedStringSlice(o.Object, "spec", "backend", "mcp", "authorization", "policy", "matchExpressions")
		if len(e) != 1 || !strings.HasSuffix(e[0], consoleTestMCPSuffix) {
			missing = append(missing, o.GetName())
		}
	}
	return missing
}

// --- the model side (step 2) ---

// llmModelObject: an AgentgatewayModel that has an authorization of its own (not a router's or a failover's virtual model).
func llmModelObject(o *unstructured.Unstructured) bool {
	if o.GetKind() != "AgentgatewayModel" || o.GetLabels()[RouterLabel] != "" || isFailover(o) {
		return false
	}
	_, ok, _ := unstructured.NestedMap(o.Object, "spec", "policies", "authorization", "policy")
	return ok
}

var modelAuthPath = []string{"spec", "policies", "authorization", "policy", "matchExpressions"}

// modelClause is the clause of a model object: a test key for the Model reaches the objects made for that Model, and no
// other. A fallback copy carries the label of the fallback's Model, so it must not use modelOf: it refuses test keys.
func modelClause(o *unstructured.Unstructured) string {
	if o.GetLabels()[FallbackTargetLabel] != "" {
		return identity.NoConsoleTest
	}
	return identity.ConsoleTestScope(strconv.Quote("model:" + modelOf(o)))
}

func suffixOf(clause string) string { return " && (" + clause + ")" }

// routerLines returns the lines of a router's virtual model.
func routerLines(o *unstructured.Unstructured) []any {
	l, _, _ := unstructured.NestedSlice(o.Object, "spec", "virtualModel", "conditional", "targets")
	return l
}

// AddConsoleTestLLMClause adds the model-side clause to the final object list, last (after audit-only relaxing, routers and
// the unpriced refusal): each model object gets the clause of its Model, each fallback copy and each router line gets the
// refusal. Calling it twice changes nothing.
func AddConsoleTestLLMClause(objs []*unstructured.Unstructured) {
	for _, o := range objs {
		switch {
		case llmModelObject(o):
			e, _, _ := unstructured.NestedStringSlice(o.Object, modelAuthPath...)
			if len(e) != 1 || strings.HasSuffix(e[0], suffixOf(modelClause(o))) {
				continue
			}
			_ = unstructured.SetNestedStringSlice(o.Object, []string{"(" + e[0] + ")" + suffixOf(modelClause(o))}, modelAuthPath...)
		case o.GetKind() == "AgentgatewayModel" && o.GetLabels()[RouterLabel] != "":
			lines := routerLines(o)
			for _, l := range lines {
				m, _ := l.(map[string]any)
				if w, _ := m["when"].(string); w != "" && !strings.HasSuffix(w, suffixOf(identity.NoConsoleTest)) {
					m["when"] = "(" + w + ")" + suffixOf(identity.NoConsoleTest)
				}
			}
			_ = unstructured.SetNestedSlice(o.Object, lines, "spec", "virtualModel", "conditional", "targets")
		}
	}
}

// llmClauseOK reports whether one object of the model side carries what it must (true for an object that is not on that side).
func llmClauseOK(o *unstructured.Unstructured) bool {
	switch {
	case llmModelObject(o):
		e, _, _ := unstructured.NestedStringSlice(o.Object, modelAuthPath...)
		return len(e) == 1 && strings.HasSuffix(e[0], suffixOf(modelClause(o)))
	case o.GetKind() == "AgentgatewayModel" && o.GetLabels()[RouterLabel] != "":
		for _, l := range routerLines(o) {
			m, _ := l.(map[string]any)
			if w, _ := m["when"].(string); !strings.HasSuffix(w, suffixOf(identity.NoConsoleTest)) {
				return false
			}
		}
	}
	return true
}

// ConsoleTestLLMMissing returns the model-side objects of the list that lack their clause (the inventory check).
func ConsoleTestLLMMissing(objs []*unstructured.Unstructured) []string {
	var missing []string
	for _, o := range objs {
		if !llmClauseOK(o) {
			missing = append(missing, o.GetName())
		}
	}
	return missing
}

// ConsoleTestLLMLiveMissing is ConsoleTestMCP's live check for the model side: the live object must be Ambit's own and pass
// the same check as the desired one.
func ConsoleTestLLMLiveMissing(ctx context.Context, live client.Reader, ns string, objs []*unstructured.Unstructured) []string {
	var missing []string
	// One List for the namespace, not one Get per model object. If it fails, no live object is proven: all are missing.
	var liveByName map[string]*unstructured.Unstructured
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(AgentgatewayModelGVK)
	if err := live.List(ctx, list, client.InNamespace(ns)); err == nil {
		liveByName = make(map[string]*unstructured.Unstructured, len(list.Items))
		for i := range list.Items {
			liveByName[list.Items[i].GetName()] = &list.Items[i]
		}
	} else {
		missing = append(missing, "AgentgatewayModel list") // even with no model object wanted, an unread namespace proves nothing
	}
	for _, o := range objs {
		if o.GetKind() != "AgentgatewayModel" || (!llmModelObject(o) && o.GetLabels()[RouterLabel] == "") {
			continue
		}
		// The live object must be the same kind of object: a model object whose authorization block is gone has no clause to
		// check, and is not "outside the scope" of the clause.
		if cur := liveByName[o.GetName()]; cur == nil || !ownedByAmbit(cur) || llmModelObject(o) != llmModelObject(cur) || !llmClauseOK(cur) {
			missing = append(missing, o.GetName())
		}
	}
	// An Ambit model object the controller no longer wants (and has not deleted yet, for example one named by an older Ambit
	// version) still serves: it must carry the clause too.
	want := map[string]bool{}
	for _, o := range objs {
		if o.GetKind() == "AgentgatewayModel" {
			want[o.GetName()] = true
		}
	}
	for name, cur := range liveByName {
		// It must be a model object or a router that carries its clause: an object with no authorization block at all (and no
		// router label) passes llmClauseOK, but it would serve a test key.
		if !want[name] && ownedByAmbit(cur) && !((llmModelObject(cur) || cur.GetLabels()[RouterLabel] != "") && llmClauseOK(cur)) {
			missing = append(missing, name)
		}
	}
	// The chart's LLM auth policy must be the one that lets a test key use the chat path only (it deploys with the chart, and the
	// gateway may still serve the older one for a moment after an upgrade).
	pol := &unstructured.Unstructured{}
	pol.SetGroupVersionKind(schema.GroupVersionKind{Group: "agentgateway.dev", Version: "v1alpha1", Kind: "AgentgatewayPolicy"})
	if err := live.Get(ctx, client.ObjectKey{Namespace: ns, Name: LLMAuthPolicy}, pol); err != nil || !llmAuthLimitsTestKeys(pol) {
		missing = append(missing, LLMAuthPolicy)
	}
	return missing
}

// LLMAuthPolicy is the chart's AgentgatewayPolicy of the LLM route (charts/ambit/templates/llm.yaml).
const LLMAuthPolicy = "ambit-llm-auth"

func llmAuthLimitsTestKeys(p *unstructured.Unstructured) bool {
	e, _, _ := unstructured.NestedStringSlice(p.Object, "spec", "traffic", "authorization", "policy", "matchExpressions")
	return slices.Contains(e, identity.NoConsoleTest+` || request.path == "/v1/chat/completions"`)
}
