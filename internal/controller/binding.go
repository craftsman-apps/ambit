package controller

import (
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"strconv"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// DestinationHash names a server URL in the broker path (Task 6). A gateway still running an older
// configuration carries the old URL's hash, so the broker can refuse it a token.
func DestinationHash(rawURL string) string {
	sum := sha256.Sum256([]byte(rawURL))
	return hex.EncodeToString(sum[:])[:16]
}

// BindServers drops every Server that names a Connection bound to another URL: a user's token for an app
// must never go anywhere but that app's server.
func BindServers(servers []v1.Server, conns []v1.Connection) ([]v1.Server, map[string]string) {
	bound := map[string]string{}
	for _, c := range conns {
		bound[c.Name] = c.Spec.ServerURL
	}
	var kept []v1.Server
	refused := map[string]string{}
	for _, s := range servers {
		if want := bound[s.Spec.Connection]; s.Spec.Connection != "" && want != "" && Endpoint(s) != want {
			refused[s.Name] = "connection " + s.Spec.Connection + " is bound to " + want + "; this server's address is " + Endpoint(s)
			continue
		}
		kept = append(kept, s)
	}
	return kept, refused
}

// ReasonSecretRefused is the Ready reason of a Server whose environment takes a value from one of Ambit's own Secrets.
const ReasonSecretRefused = "SecretRefused"

// RefuseOwnSecrets drops every image Server whose environment takes a value from one of Ambit's own Secrets (v1.OwnSecretRefused;
// configured are the names that the install's values give to them), and says why in its Ready condition. The Secret's value is
// never read, and the message has only its name. A refused Server has no MCPServer and no network policy (the deletions of the
// reconciler remove the ones it had).
func RefuseOwnSecrets(servers []v1.Server, configured []string) ([]v1.Server, map[string]metav1.Condition) {
	var kept []v1.Server
	refused := map[string]metav1.Condition{}
	for _, s := range servers {
		if variable, secret, found := v1.ServerOwnSecret(s.Spec, configured); found {
			refused[s.Name] = cond(metav1.ConditionFalse, ReasonSecretRefused,
				"the environment variable "+variable+" takes its value from the Secret "+secret+", which Ambit uses itself, so this server does not run. Copy the value into a Secret with another name and set spec.env to that Secret")
			continue
		}
		kept = append(kept, s)
	}
	return kept, refused
}

// BrokerPath is the extAuth path for one per-user server: destination-checked for a bound Connection.
func BrokerPath(s v1.Server, bound bool) string {
	if !bound {
		return "/v1/connection/" + s.Spec.Connection
	}
	return "/v1/connection/" + url.PathEscape(s.Spec.Connection) + "/server/" + url.PathEscape(s.Name) + "/" + DestinationHash(Endpoint(s))
}

// SetBrokerPaths gives every per-user server whose Connection has serverURL the destination-checked path.
func SetBrokerPaths(objs []*unstructured.Unstructured, servers []v1.Server, conns []v1.Connection) {
	bound := map[string]bool{}
	for _, c := range conns {
		bound[c.Name] = c.Spec.ServerURL != ""
	}
	byPolicy := map[string]v1.Server{}
	for _, s := range servers {
		byPolicy["ambit-conn-"+s.Name] = s
	}
	for _, o := range objs {
		s, ok := byPolicy[o.GetName()]
		if !ok || o.GetKind() != "AgentgatewayPolicy" || s.Spec.Connection == "" {
			continue
		}
		_ = unstructured.SetNestedField(o.Object, strconv.Quote(BrokerPath(s, bound[s.Spec.Connection])), "spec", "backend", "extAuth", "http", "path")
	}
}

// Reasons of the Ready condition of a Server that is marked for the public front door but cannot be served there.
const (
	ReasonFrontDoorNotAcknowledged = "FrontDoorNotAcknowledged"
	ReasonFrontDoorConnection      = "FrontDoorConnection"
)

// GateFrontDoor drops every Server that is marked for the public front door (spec.frontDoor.enabled) without being
// ready to be there. Such a server is not served at all, on neither Gateway, and says why in Ready: a half-written
// decision to expose a server must not leave it open somewhere. Two causes:
//   - the admin has not acknowledged that the server's errors and notifications are not masked (issue 333);
//   - the server has a Connection: its calls would carry a person's own app token, and the front door does not hand
//     that out until the token broker checks each agent's consent (a later change of this release series).
func GateFrontDoor(servers []v1.Server) ([]v1.Server, map[string]metav1.Condition) {
	var kept []v1.Server
	refused := map[string]metav1.Condition{}
	for _, s := range servers {
		f := s.Spec.FrontDoor
		switch {
		case f == nil || !f.Enabled:
			kept = append(kept, s)
		case !f.AcceptUnmaskedServerMessages:
			refused[s.Name] = cond(metav1.ConditionFalse, ReasonFrontDoorNotAcknowledged,
				"spec.frontDoor.enabled is set, but spec.frontDoor.acceptUnmaskedServerMessages is not: ambit-guard masks only the result of a tool call, so this server's error messages and notifications would reach hosted agents unmasked (issue 333). Set acceptUnmaskedServerMessages: true if this server never puts personal data into them, or remove spec.frontDoor")
		case s.Spec.Connection != "":
			refused[s.Name] = cond(metav1.ConditionFalse, ReasonFrontDoorConnection,
				"spec.frontDoor.enabled is set on a server with connection "+s.Spec.Connection+": the front door does not carry a person's own app token yet. Remove spec.frontDoor or spec.connection")
		default:
			kept = append(kept, s)
		}
	}
	return kept, refused
}
