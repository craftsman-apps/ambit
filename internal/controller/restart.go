package controller

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
)

// A stdio server keeps the version of the first request after its start, so one that refuses ServerProtocolVersion may
// only be locked, and the answer of a server that speaks nothing older is the same. Its pod is restarted once: an env
// variable on the generated MCPServer, which ToolHive passes to the pod, carries the Server generation that the restart
// was done for. The object is the memory of it, so it survives a restart of the controller.
const (
	restartEnv = "AMBIT_SERVER_RESTART"
	// restartGrace is how long a refusal or no answer counts as the pod being replaced.
	restartGrace = 3 * time.Minute

	newestVersionOnlyMessage = "This server accepts only MCP 2026-07-28. Ambit speaks " + ServerProtocolVersion +
		" and older with servers. Use a version of the server that also accepts " + ServerProtocolVersion + "."
	restartingMessage = "Restarting once, because the server was locked to a newer MCP version"
)

type restartState struct {
	done    map[types.UID]string    // the value on each MCPServer, as this pass read it
	wanted  map[types.UID]string    // a value asked for that the MCPServer does not have yet
	until   map[types.UID]time.Time // while the pod is being replaced
	refuses map[types.UID]bool      // Servers that refuse ServerProtocolVersion, until one answers in it
}

func setsRestartEnv(s v1.Server) bool {
	return slices.ContainsFunc(s.Spec.Env, func(e v1.ServerEnv) bool { return e.Name == restartEnv })
}

// noteVersion records what a read of the server said about the version, and asks for the one restart of its generation.
func (r *Reconciler) noteVersion(s v1.Server, err error) {
	st := &r.restarts
	if st.refuses == nil {
		st.refuses, st.wanted, st.until = map[types.UID]bool{}, map[types.UID]string{}, map[types.UID]time.Time{}
	}
	switch {
	case err == nil:
		delete(st.refuses, s.UID)
		delete(st.until, s.UID)
	case refusesProtocolVersion(err):
		st.refuses[s.UID] = true
		gen := strconv.FormatInt(s.Generation, 10)
		if s.Spec.URL == "" && !setsRestartEnv(s) && st.done[s.UID] != gen && st.wanted[s.UID] != gen {
			st.wanted[s.UID], st.until[s.UID] = gen, r.now().Add(restartGrace)
		}
	}
}

// restartCondition is what Ready says instead of c about a server that refuses the version, and until when it may change
// by itself (zero: it does not).
func (r *Reconciler) restartCondition(s v1.Server, namespace string, c metav1.Condition) (metav1.Condition, time.Time) {
	if until, ok := r.restarts.until[s.UID]; ok && r.now().Before(until) {
		return cond(metav1.ConditionFalse, "Restarting", restartingMessage), until
	}
	if !r.restarts.refuses[s.UID] || (c.Status != metav1.ConditionTrue && c.Reason != "Starting") {
		return c, time.Time{}
	}
	msg := newestVersionOnlyMessage
	if s.Spec.URL == "" && setsRestartEnv(s) {
		msg += fmt.Sprintf(" This Server sets the env %s itself, so Ambit does not restart its pod. If the server does speak %s, restart it by hand: kubectl -n %s delete pod -l app=%s,toolhive=true",
			restartEnv, ServerProtocolVersion, namespace, s.Name)
	}
	return cond(metav1.ConditionFalse, "NewestVersionOnly", msg), time.Time{}
}

// readRestartEnv is the value that an MCPServer carries, "" without one.
func readRestartEnv(o *unstructured.Unstructured) string {
	env, _, _ := unstructured.NestedSlice(o.Object, "spec", "env")
	for _, e := range env {
		if m, ok := e.(map[string]any); ok && m["name"] == restartEnv {
			v, _ := m["value"].(string)
			return v
		}
	}
	return ""
}

// addRestartEnv puts the restart value on the generated MCPServers: the one asked for, else the one they have.
func (r *Reconciler) addRestartEnv(objs []*unstructured.Unstructured, servers []v1.Server) error {
	var errs []error
	for _, s := range servers {
		v := r.restarts.wanted[s.UID]
		if v == "" || v == r.restarts.done[s.UID] {
			delete(r.restarts.wanted, s.UID)
			v = r.restarts.done[s.UID]
		}
		if v == "" || setsRestartEnv(s) {
			continue
		}
		for _, o := range objs {
			if o.GetKind() != "MCPServer" || o.GetName() != s.Name {
				continue
			}
			env, _, _ := unstructured.NestedSlice(o.Object, "spec", "env")
			errs = append(errs, unstructured.SetNestedSlice(o.Object, append(env, map[string]any{"name": restartEnv, "value": v}), "spec", "env"))
		}
	}
	return errors.Join(errs...)
}
