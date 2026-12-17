package controller

import (
	"encoding/json"
	"sort"
	"strconv"
	"strings"

	"github.com/craftsman-apps/ambit/internal/identity"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// OffboardedConfigMap is written by the console's SCIM receiver: the emails of deactivated users.
const OffboardedConfigMap = "ambit-offboarded"

// OffboardedEmails reads the list, keeping emails that pass the shared email rule (identity.CanonicalEmail), in
// canonical form. strconv.Quote makes each a safe CEL string literal.
func OffboardedEmails(cm *corev1.ConfigMap) (ok, rejected []string) { return emailList(cm, "emails") }

// HeldEmails reads the addresses that wait for an admin's decision (key held, written by the console when an address
// arrives with another identity provider account). They are refused like the offboarded ones, with their own reason.
func HeldEmails(cm *corev1.ConfigMap) (ok, rejected []string) { return emailList(cm, "held") }

// UnionEmails is the sorted list of every address in the lists, once each: what the offboarding policy refuses.
func UnionEmails(lists ...[]string) []string {
	seen := map[string]bool{}
	var out []string
	for _, l := range lists {
		for _, e := range l {
			if !seen[e] {
				seen[e] = true
				out = append(out, e)
			}
		}
	}
	sort.Strings(out)
	return out
}

func emailList(cm *corev1.ConfigMap, key string) (ok, rejected []string) {
	var emails []string
	_ = json.Unmarshal([]byte(cm.Data[key]), &emails)
	for _, e := range emails {
		if c, good := identity.CanonicalEmail(e); good {
			ok = append(ok, c)
		} else {
			rejected = append(rejected, e)
		}
	}
	sort.Strings(ok)
	return ok, rejected
}

// maxOffboardExpr is the most characters of one expression of the offboarding policy; the CRD allows 16,384 for each one.
const maxOffboardExpr = 15000

// offboardedExprs makes one expression for each part of the list. The expressions of a policy must all be true (CRD:
// "must all evaluate to true"), so a person on any part is refused, and the list can be any length: one expression holds about
// 450 ordinary emails. The parts are made in one pass and written in one object: no person is on no part while the list changes.
func offboardedExprs(emails []string) []string {
	if len(emails) == 0 {
		return []string{"true"}
	}
	head, tail := "!("+principal()+" in [", "])"
	var exprs []string
	var part []string
	size := len(head) + len(tail)
	flush := func() {
		if len(part) > 0 {
			exprs = append(exprs, head+strings.Join(part, ", ")+tail)
			part, size = nil, len(head)+len(tail)
		}
	}
	for _, e := range emails {
		q := strconv.Quote(e)
		if size+len(q)+2 > maxOffboardExpr {
			flush()
		}
		part = append(part, q)
		size += len(q) + 2
	}
	flush()
	return exprs
}

// offboardedPolicy requires that the request's identity (key or JWT) is not a deactivated user, so tokens and keys
// stop working now instead of when they expire (journey A4). Require, not Deny: a Deny whose expression errors does
// not deny.
func offboardedPolicy(cm *corev1.ConfigMap, emails []string, routes []string) *unstructured.Unstructured {
	exprs := make([]any, 0, 1)
	for _, e := range offboardedExprs(emails) {
		exprs = append(exprs, e)
	}
	var refs []any
	for _, r := range routes {
		refs = append(refs, map[string]any{"group": "gateway.networking.k8s.io", "kind": "HTTPRoute", "name": r})
	}
	o := generated("agentgateway.dev/v1alpha1", "AgentgatewayPolicy", "ambit-offboarded", cm.Namespace, map[string]any{
		"targetRefs": refs,
		"traffic": map[string]any{"authorization": map[string]any{
			"action": "Require",
			"policy": map[string]any{"matchExpressions": exprs},
		}},
	})
	o.SetOwnerReferences([]metav1.OwnerReference{{APIVersion: "v1", Kind: "ConfigMap", Name: cm.Name, UID: cm.UID}})
	return o
}
