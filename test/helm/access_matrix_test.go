//go:build helm

// The CD-19 access matrix (LLD §10.2): the rendered AuthorizationPolicies and
// NetworkPolicies admit exactly the callers and peers the table lists, and
// fail on any extra principal, path, method or namespace. Run: make
// helm-access-check.
package helm_test

import (
	"encoding/json"
	"reflect"
	"sort"
	"strings"
	"testing"
)

const (
	gatewayPrincipal      = "cluster.local/ns/envoy-gateway-system/sa/envoy-gateway"
	entitlementsPrincipal = "cluster.local/ns/commercial/sa/commercial-entitlements"
	billingPrincipal      = "cluster.local/ns/billing/sa/commercial-billing"
)

// rule is one AuthorizationPolicy rule reduced to what the matrix pins.
type rule struct {
	Principals, Namespaces, Methods, Paths, Ports string
}

func (r rule) String() string { b, _ := json.Marshal(r); return string(b) }

func rules(t *testing.T, policy map[string]any) []string {
	t.Helper()
	var out []string
	for _, r := range list(dig(policy, "spec"), "rules") {
		var x rule
		for _, f := range list(r, "from") {
			src := dig(f, "source")
			x.Principals += strings.Join(strs(src, "principals"), ",")
			x.Namespaces += strings.Join(strs(src, "namespaces"), ",")
		}
		for _, to := range list(r, "to") {
			op := dig(to, "operation")
			x.Methods += strings.Join(strs(op, "methods"), ",")
			x.Paths += strings.Join(strs(op, "paths"), ",")
			x.Ports += strings.Join(strs(op, "ports"), ",")
		}
		out = append(out, x.String())
	}
	sort.Strings(out)
	return out
}

func want(rs ...rule) []string {
	var out []string
	for _, r := range rs {
		out = append(out, r.String())
	}
	sort.Strings(out)
	return out
}

var (
	metricsRule = rule{Methods: "GET", Ports: "9090"}
	probesRule  = rule{Methods: "GET", Paths: "/livez,/readyz"}
)

func TestAuthorizationPolicy_Matrix(t *testing.T) {
	for _, overlay := range []string{"", "values-staging.yaml", "values-prod.yaml"} {
		t.Run("base+"+overlay, func(t *testing.T) {
			docs := render(t, overlay)
			if n := len(ofKind(docs, "AuthorizationPolicy")); n != 3 {
				t.Fatalf("AuthorizationPolicies = %d, want 3 (api, ingest, worker)", n)
			}
			api := find(docs, "AuthorizationPolicy", serviceName+"-api")
			if api == nil || dig(api, "spec")["action"] != "ALLOW" {
				t.Fatalf("api AuthorizationPolicy missing or not ALLOW: %v", api)
			}
			if got, w := rules(t, api), want(
				rule{Principals: gatewayPrincipal, Paths: "/api/v1/tenants/*,/api/v1/operator/*"},
				rule{Principals: entitlementsPrincipal, Paths: "/api/v1/internal/*"},
				rule{Principals: billingPrincipal, Methods: "GET", Paths: "/api/v1/internal/tenants/{*}/usage"},
				metricsRule, probesRule,
			); !reflect.DeepEqual(got, w) {
				t.Errorf("api rules:\n got %v\nwant %v", got, w)
			}
			if got := dig(api, "spec", "selector", "matchLabels")["app.kubernetes.io/component"]; got != "api" {
				t.Errorf("api policy selects component %v, want api", got)
			}
			for _, c := range []string{"ingest", "worker"} {
				p := find(docs, "AuthorizationPolicy", serviceName+"-"+c)
				if p == nil {
					t.Fatalf("%s AuthorizationPolicy missing", c)
				}
				if got, w := rules(t, p), want(metricsRule, probesRule); !reflect.DeepEqual(got, w) {
					t.Errorf("%s takes only metrics and probes:\n got %v\nwant %v", c, got, w)
				}
			}
		})
	}
}

// Prometheus inside the mesh is matched by namespace instead.
func TestAuthorizationPolicy_MeshScrape(t *testing.T) {
	api := find(render(t, "values-prod.yaml", "--set", "metrics.scrapeMode=mesh"), "AuthorizationPolicy", serviceName+"-api")
	found := false
	for _, r := range rules(t, api) {
		if strings.Contains(r, `"Namespaces":"observability"`) && strings.Contains(r, `"Ports":"9090"`) {
			found = true
		}
	}
	if !found {
		t.Errorf("mesh scrape: no observability-namespace rule on 9090: %v", rules(t, api))
	}
	pa := find(render(t, "values-prod.yaml", "--set", "metrics.scrapeMode=mesh"), "PeerAuthentication", serviceName)
	if _, ok := dig(pa, "spec")["portLevelMtls"]; ok {
		t.Error("mesh scrape: no PERMISSIVE port")
	}
}

// PeerAuthentication STRICT on every pod; only the metrics port is
// PERMISSIVE in plaintext scrape mode. Dev has no mesh and no Istio policy.
func TestPeerAuthentication(t *testing.T) {
	pa := find(render(t, "values-prod.yaml"), "PeerAuthentication", serviceName)
	if pa == nil {
		t.Fatal("PeerAuthentication missing")
	}
	if got := dig(pa, "spec", "mtls")["mode"]; got != "STRICT" {
		t.Errorf("mtls = %v, want STRICT", got)
	}
	if _, ok := dig(pa, "spec", "selector", "matchLabels")["app.kubernetes.io/component"]; ok {
		t.Error("PeerAuthentication must select every component")
	}
	if got := dig(pa, "spec", "portLevelMtls", "9090")["mode"]; got != "PERMISSIVE" {
		t.Errorf("metrics port mtls = %v, want PERMISSIVE", got)
	}
	dev := render(t, "values-dev.yaml")
	if n := len(ofKind(dev, "AuthorizationPolicy")) + len(ofKind(dev, "PeerAuthentication")); n != 0 {
		t.Errorf("dev has no mesh, yet renders %d Istio policies", n)
	}
}

// peer is one NetworkPolicy peer reduced to namespace and pod labels.
func peers(rs []map[string]any, dir string) []string {
	var out []string
	for _, r := range rs {
		var ports []string
		for _, p := range list(r, "ports") {
			ports = append(ports, strings.TrimSuffix(strings.TrimPrefix(jsonOf(p["port"]), `"`), `"`))
		}
		for _, p := range list(r, dir) {
			out = append(out, jsonOf(p)+" "+strings.Join(ports, ","))
		}
		if len(list(r, dir)) == 0 {
			out = append(out, "any "+strings.Join(ports, ","))
		}
	}
	sort.Strings(out)
	return out
}

func jsonOf(v any) string { b, _ := json.Marshal(v); return string(b) }

func TestNetworkPolicy_Ingress(t *testing.T) {
	docs := render(t, "values-prod.yaml")
	nps := ofKind(docs, "NetworkPolicy")
	if len(nps) != 5 {
		t.Fatalf("NetworkPolicies = %d, want 5 (api, ingest, worker, jobs, migrate)", len(nps))
	}
	ns := func(n string) string {
		return `{"namespaceSelector":{"matchLabels":{"kubernetes.io/metadata.name":"` + n + `"}}}`
	}
	api := list(dig(find(docs, "NetworkPolicy", serviceName+"-api"), "spec"), "ingress")
	wantAPI := []string{
		ns("envoy-gateway-system") + " 8080",
		`{"namespaceSelector":{"matchLabels":{"kubernetes.io/metadata.name":"commercial"}},"podSelector":{"matchExpressions":[{"key":"app.kubernetes.io/name","operator":"In","values":["commercial-entitlements","commercial-entitlements-reconciler"]}]}} 8080`,
		`{"namespaceSelector":{"matchLabels":{"kubernetes.io/metadata.name":"billing"}},"podSelector":{"matchLabels":{"app.kubernetes.io/name":"commercial-billing"}}} 8080`,
		ns("observability") + " 9090",
	}
	sort.Strings(wantAPI)
	if got := peers(api, "from"); !reflect.DeepEqual(got, wantAPI) {
		t.Errorf("api ingress:\n got %v\nwant %v", got, wantAPI)
	}
	for _, c := range []string{"ingest", "worker"} {
		in := list(dig(find(docs, "NetworkPolicy", serviceName+"-"+c), "spec"), "ingress")
		if got, w := peers(in, "from"), []string{ns("observability") + " 9090"}; !reflect.DeepEqual(got, w) {
			t.Errorf("%s ingress: got %v, want metrics only", c, got)
		}
	}
	for _, c := range []string{"jobs", "migrate"} {
		spec := dig(find(docs, "NetworkPolicy", serviceName+"-"+c), "spec")
		if len(list(spec, "ingress")) != 0 || !strings.Contains(jsonOf(spec["policyTypes"]), "Ingress") {
			t.Errorf("%s: must deny all ingress: %v", c, spec)
		}
	}
}

// USG-INV-11: no egress to IAM services, except Audit Log from the api (AL-5).
// The worker reaches no AWS endpoint and no Audit Log; ingest no Entitlements.
func TestNetworkPolicy_Egress(t *testing.T) {
	docs := render(t, "values-prod.yaml")
	egress := func(c string) string {
		return jsonOf(list(dig(find(docs, "NetworkPolicy", serviceName+"-"+c), "spec"), "egress"))
	}
	for _, c := range []string{"api", "ingest", "worker", "jobs", "migrate"} {
		e := egress(c)
		iam := strings.Count(e, `"kubernetes.io/metadata.name":"iam"`)
		switch {
		case c == "api" && (iam != 1 || !strings.Contains(e, `"app.kubernetes.io/name":"iam-audit-log"`)):
			t.Errorf("api: want exactly one IAM egress, to iam-audit-log: %s", e)
		case c != "api" && iam != 0:
			t.Errorf("%s: egress to the iam namespace (USG-INV-11): %s", c, e)
		}
		if !strings.Contains(e, `"cidr":"10.20.0.0/24"`) {
			t.Errorf("%s: Postgres egress not limited to postgresCIDRs", c)
		}
		if strings.Contains(e, `"cidr":"0.0.0.0/0"`) != (c == "api" || c == "ingest" || c == "jobs") {
			t.Errorf("%s: AWS egress presence wrong: %s", c, e)
		}
		ent := strings.Contains(e, `"app.kubernetes.io/name":"commercial-entitlements"`)
		if ent != (c == "api" || c == "worker" || c == "jobs") {
			t.Errorf("%s: Entitlements egress = %v", c, ent)
		}
	}
	if strings.Contains(egress("migrate"), "15012") {
		t.Error("migrate has no sidecar: no istiod egress")
	}
	if !strings.Contains(egress("worker"), `"port":6379`) || strings.Contains(egress("api"), `"port":6379`) {
		t.Error("only the worker and the jobs reach the rate-limit Valkey")
	}
	withAPI := render(t, "values-prod.yaml", "--set", "networkPolicy.configAPIs[0].namespace=platform-edge",
		"--set", "networkPolicy.configAPIs[0].podLabels.app=ratelimit-config")
	if e := jsonOf(list(dig(find(withAPI, "NetworkPolicy", serviceName+"-worker"), "spec"), "egress")); !strings.Contains(e, "platform-edge") {
		t.Errorf("configAPIs not added to the worker's egress: %s", e)
	}
}
