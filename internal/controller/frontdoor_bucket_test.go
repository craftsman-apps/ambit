package controller

import (
	"os"
	"strings"
	"testing"

	"github.com/google/cel-go/cel"
	"helm.sh/helm/v4/pkg/chart/common"
	"helm.sh/helm/v4/pkg/chart/common/util"
	chart "helm.sh/helm/v4/pkg/chart/v2"
	"helm.sh/helm/v4/pkg/engine"
)

// renderBucket renders the chart's template "ambit.frontdoor.bucket" (the CEL expression of the source limit's bucket) for the given values.
func renderBucket(t *testing.T, oauth bool) string {
	t.Helper()
	tpl, err := os.ReadFile("../../charts/ambit/templates/_frontdoor.tpl")
	if err != nil {
		t.Fatal(err)
	}
	c := &chart.Chart{Metadata: &chart.Metadata{APIVersion: "v2", Name: "bucket", Version: "0.1.0"}, Templates: []*common.File{
		{Name: "templates/_frontdoor.tpl", Data: tpl},
		{Name: "templates/out.txt", Data: []byte(`{{ include "ambit.frontdoor.bucket" . }}`)}}}
	vals, err := util.ToRenderValues(c, map[string]any{
		"oauth":     map[string]any{"enabled": oauth},
		"frontDoor": map[string]any{"authHost": "Auth.Example.com", "host": "MCP.example.com"}}, common.ReleaseOptions{Name: "t", Namespace: "ns"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	out, err := engine.Render(c, vals)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(out["bucket/templates/out.txt"])
}

// #940: the bucket of a request is chosen by the host name that agentgateway looked the route up with (destination.hostname), so every spelling of
// the sign-in host and of the MCP host is in the same bucket, and a host that only looks like one of them (a user name before it, a longer name)
// does not move a request into another host's bucket.
func TestFrontDoorBucketIsTheSameForEverySpellingOfAHost(t *testing.T) {
	expr := renderBucket(t, true)
	if strings.Contains(expr, "request.host") {
		t.Fatalf("the bucket still reads the Host header: %s", expr)
	}
	env, err := cel.NewEnv(cel.Variable("request", cel.DynType), cel.Variable("destination", cel.DynType))
	if err != nil {
		t.Fatal(err)
	}
	ast, iss := env.Compile(expr)
	if iss.Err() != nil {
		t.Fatalf("does not compile: %v\n%s", iss.Err(), expr)
	}
	prg, err := env.Program(ast)
	if err != nil {
		t.Fatal(err)
	}
	bucket := func(spelling, path string, headers map[string]any, noHostname bool) string {
		dest := map[string]any{"hostname": normalizedHost(spelling)}
		if noHostname {
			dest = map[string]any{}
		}
		if headers == nil {
			headers = map[string]any{}
		}
		v, _, err := prg.Eval(map[string]any{"request": map[string]any{"path": path, "headers": headers}, "destination": dest})
		if err != nil {
			t.Fatalf("host %q, path %s: %v", spelling, path, err)
		}
		return v.Value().(string)
	}
	jwt := map[string]any{"authorization": "Bearer eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiJ4In0.c2ln"}
	for _, tc := range []struct {
		host, path string
		headers    map[string]any
		want       string
	}{
		{"auth.example.com", "/oauth2/token", nil, "token"},
		{"auth.example.com", "/oauth2/revoke", nil, "token"},
		{"auth.example.com", "/register", nil, "registration"},
		{"auth.example.com", "/.well-known/oauth-authorization-server", nil, "discovery"},
		{"auth.example.com", "/login", nil, "signin"},
		{"mcp.example.com", "/mcp", nil, "discovery"},
		{"mcp.example.com", "/mcp", map[string]any{"x-api-key": "k"}, "mcp"},
		{"mcp.example.com", "/mcp", jwt, "bearer"},
		{"mcp.example.com", "/oauth2/token", nil, "mcp"}, // a path of the sign-in host on the MCP host stays in mcp
	} {
		spellings := []string{tc.host, strings.ToUpper(tc.host), strings.ToUpper(tc.host[:1]) + tc.host[1:], tc.host + ":443", tc.host + ".", strings.ToUpper(tc.host) + ".:8443", "someone@" + tc.host, "u:p@" + tc.host + ":80"}
		for _, sp := range spellings {
			if got := bucket(sp, tc.path, tc.headers, false); got != tc.want {
				t.Errorf("host %q, path %s: bucket %q, want %q", sp, tc.path, got, tc.want)
			}
		}
	}
	// a host that is not one of the two, and a request without the name, are in "mcp" (the smallest limit), never in a sign-in bucket
	for _, other := range []string{"auth.example.com.evil.test", "xauth.example.com", "other.example.com", ""} {
		if got := bucket(other, "/oauth2/token", nil, false); got != "mcp" {
			t.Errorf("host %q: bucket %q, want mcp", other, got)
		}
	}
	if got := bucket("auth.example.com", "/oauth2/token", nil, true); got != "mcp" {
		t.Errorf("no destination.hostname: bucket %q, want mcp", got)
	}
	// without OAuth every request is in "mcp"
	if got := renderBucket(t, false); got != `"mcp"` {
		t.Errorf("without OAuth: %s", got)
	}
}
