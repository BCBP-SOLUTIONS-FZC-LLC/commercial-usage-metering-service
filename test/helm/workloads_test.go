//go:build helm

// Workload rules (LLD §10.5, §11, §13): CronJobs, per-process secrets, Istio
// native sidecars, rollout, autoscaling, render-time guards, gateway routes,
// alerts and their runbooks.
package helm_test

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
)

func containers(tpl map[string]any) []map[string]any { return list(dig(tpl, "spec"), "containers") }

// envOf returns a container's plain env values and its secret keys (by Secret).
func envOf(c map[string]any) (map[string]string, map[string][]string) {
	plain, secret := map[string]string{}, map[string][]string{}
	for _, e := range list(c, "env") {
		name, _ := e["name"].(string)
		if ref := dig(e, "valueFrom", "secretKeyRef"); ref != nil {
			s, _ := ref["name"].(string)
			secret[s] = append(secret[s], name)
			continue
		}
		v, _ := e["value"].(string)
		plain[name] = v
	}
	return plain, secret
}

// Audit Log D-33: staging and prod suspend the three jobs that publish
// UsagePeriodClosed until the usage-audit-q filter is confirmed; dev runs them.
func TestCronJobs_PeriodCloseHold(t *testing.T) {
	held := map[string]bool{"period-close": true, "period-close-catchup": true, "late-usage-reclose": true}
	for _, ov := range []string{"values-staging.yaml", "values-prod.yaml", "values-dev.yaml"} {
		for _, cj := range ofKind(render(t, ov), "CronJob") {
			name := strings.TrimPrefix(dig(cj, "metadata")["name"].(string), serviceName+"-")
			want := held[name] && ov != "values-dev.yaml"
			if got, _ := dig(cj, "spec")["suspend"].(bool); got != want {
				t.Errorf("%s %s: suspend %v, want %v", ov, name, got, want)
			}
		}
	}
	// Released: the hold off runs everything.
	out, err := helmTemplate("values-prod.yaml", true, "--set", "cronjobs.holdPeriodClose=false")
	if err != nil || strings.Contains(string(out), "suspend: true") {
		t.Errorf("holdPeriodClose=false must not suspend: %v", err)
	}
}

// LLD §13.1: the seven CronJobs, their schedules, UTC, never overlapping.
func TestCronJobs(t *testing.T) {
	want := map[string]string{
		"period-close": "0 0 1 * *", "period-close-catchup": "5 * * * *", "late-usage-reclose": "20 3 * * *",
		"partition-maintenance": "0 1 * * *", "trial-usage-report": "0 5 * * *",
		"outbox-prune": "0 2 * * *", "processed-events-prune": "30 2 * * *",
	}
	got := map[string]string{}
	for _, cj := range ofKind(render(t, "values-prod.yaml"), "CronJob") {
		spec := dig(cj, "spec")
		name := strings.TrimPrefix(dig(cj, "metadata")["name"].(string), serviceName+"-")
		got[name], _ = spec["schedule"].(string)
		if spec["timeZone"] != "Etc/UTC" || spec["concurrencyPolicy"] != "Forbid" {
			t.Errorf("%s: timeZone %v, concurrencyPolicy %v", name, spec["timeZone"], spec["concurrencyPolicy"])
		}
		tpl := podTemplate(cj)
		c := containers(tpl)[0]
		if cmd := strings.Join(strs(c, "command"), " "); cmd != "/jobs --job="+name {
			t.Errorf("%s: command %q", name, cmd)
		}
		if got := dig(tpl, "metadata", "labels")["app.kubernetes.io/component"]; got != "jobs" {
			t.Errorf("%s: component %v, want jobs", name, got)
		}
		if bl := dig(cj, "spec", "jobTemplate", "spec")["backoffLimit"]; bl != 0 {
			t.Errorf("%s: backoffLimit %v, want 0 (period-close-catchup retries)", name, bl)
		}
		plain, _ := envOf(c)
		if plain["PUSHGATEWAY_URL"] == "" {
			t.Errorf("%s: no PUSHGATEWAY_URL: its metrics would be lost", name)
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("CronJobs:\n got %v\nwant %v", got, want)
	}
}

// LLD §10.1: every pod but the migrate hook runs with a native Istio sidecar
// outside dev (it exits with a Job's container); dev has none.
func TestIstioNativeSidecar(t *testing.T) {
	for overlay, inject := range map[string]string{"values-prod.yaml": "true", "values-dev.yaml": "false"} {
		for _, d := range render(t, overlay) {
			tpl := podTemplate(d)
			if tpl == nil || d["kind"] == "Job" {
				continue
			}
			a := dig(tpl, "metadata", "annotations")
			if a["sidecar.istio.io/inject"] != inject {
				t.Errorf("%s %s %v: inject = %v, want %s", overlay, d["kind"], dig(d, "metadata")["name"], a["sidecar.istio.io/inject"], inject)
			}
			if native := a["sidecar.istio.io/nativeSidecar"] == "true"; native != (inject == "true") {
				t.Errorf("%s %s %v: nativeSidecar = %v", overlay, d["kind"], dig(d, "metadata")["name"], native)
			}
		}
	}
}

// LLD §10.5: each process reads only its own keys; the schema owner's DSN is
// in the migrate hook's own Secret and nowhere else.
func TestSecretsPerProcess(t *testing.T) {
	docs := render(t, "values-prod.yaml")
	want := map[string][]string{
		"api":    {"DATABASE_SYSTEM_URL", "DATABASE_URL", "ENTITLEMENT_USAGE_QUEUE_URL", "MEMBERSHIP_USAGE_QUEUE_URL", "SNS_TOPIC_USAGE_EVENTS_ARN", "TENANT_USAGE_QUEUE_URL"},
		"ingest": {"DATABASE_SYSTEM_URL", "GATEWAY_USAGE_QUEUE_URL"}, // never calls Entitlements
		"worker": {"APICOUNT_VALKEY_URL", "DATABASE_SYSTEM_URL"},
	}
	for c, keys := range want {
		_, secret := envOf(containers(podTemplate(find(docs, "Deployment", serviceName+"-"+c)))[0])
		got := secret[serviceName]
		sort.Strings(got)
		if !reflect.DeepEqual(got, keys) || len(secret) != 1 {
			t.Errorf("%s secrets: got %v, want %v from %s only", c, secret, keys, serviceName)
		}
	}
	_, jobSecret := envOf(containers(podTemplate(find(docs, "CronJob", serviceName+"-period-close")))[0])
	sort.Strings(jobSecret[serviceName])
	if w := []string{"APICOUNT_VALKEY_URL", "DATABASE_SYSTEM_URL", "GATEWAY_USAGE_QUEUE_URL"}; !reflect.DeepEqual(jobSecret[serviceName], w) {
		t.Errorf("jobs secrets: got %v, want %v", jobSecret, w)
	}
	_, mig := envOf(containers(podTemplate(find(docs, "Job", serviceName+"-migrate")))[0])
	if !reflect.DeepEqual(mig, map[string][]string{serviceName + "-migrate": {"MIGRATION_DATABASE_URL"}}) {
		t.Errorf("migrate secrets: %v", mig)
	}

	es := find(docs, "ExternalSecret", serviceName)
	if es == nil || find(docs, "ExternalSecret", serviceName+"-migrate") == nil {
		t.Fatal("both ExternalSecrets must render by default")
	}
	var synced []string
	for _, d := range list(dig(es, "spec"), "data") {
		synced = append(synced, d["secretKey"].(string))
		if strings.Contains(d["secretKey"].(string), "MIGRATE") {
			t.Errorf("the process Secret syncs %v", d["secretKey"])
		}
	}
	if strings.Contains(strings.Join(synced, ","), "ENTITLEMENTS_SERVICE_TOKEN") {
		t.Error("prod must not sync the dev-only x-service-token")
	}
	// Staging and prod pods must not even reference the token as an optional env var.
	for _, ov := range []string{"values-staging.yaml", "values-prod.yaml"} {
		for _, c := range []string{"api", "worker"} {
			if _, sec := envOf(containers(podTemplate(find(render(t, ov), "Deployment", serviceName+"-"+c)))[0]); strings.Contains(jsonOf(sec), "ENTITLEMENTS_SERVICE_TOKEN") {
				t.Errorf("%s %s references ENTITLEMENTS_SERVICE_TOKEN", ov, c)
			}
		}
	}
	if dev := find(render(t, "values-dev.yaml"), "ExternalSecret", serviceName); !strings.Contains(jsonOf(dig(dev, "spec")["data"]), "ENTITLEMENTS_SERVICE_TOKEN") {
		t.Error("dev syncs the x-service-token")
	}
	if n := len(ofKind(render(t, "values-prod.yaml", "--set", "existingSecret=pre", "--set", "migrate.existingSecret=pre-migrate"), "ExternalSecret")); n != 0 {
		t.Errorf("existingSecret set: %d ExternalSecrets rendered", n)
	}
}

// LLD §13.1–13.3: rollout, probes, resources, HPA, PDB.
func TestDeployments(t *testing.T) {
	docs := render(t, "values-prod.yaml")
	res := map[string][2]string{"api": {"100m", "500m"}, "ingest": {"200m", "1"}, "worker": {"100m", "500m"}}
	for c, cpu := range res {
		d := find(docs, "Deployment", serviceName+"-"+c)
		if d == nil {
			t.Fatalf("Deployment %s missing", c)
		}
		if got := dig(d, "spec", "strategy", "rollingUpdate")["maxUnavailable"]; got != 0 {
			t.Errorf("%s maxUnavailable = %v, want 0", c, got)
		}
		ctr := containers(podTemplate(d))[0]
		if dig(ctr, "readinessProbe", "httpGet")["path"] != "/readyz" || dig(ctr, "livenessProbe", "httpGet")["path"] != "/livez" {
			t.Errorf("%s probes", c)
		}
		if dig(ctr, "resources", "requests")["cpu"] != cpu[0] || dig(ctr, "resources", "limits")["cpu"] != cpu[1] {
			t.Errorf("%s cpu = %v", c, dig(ctr, "resources"))
		}
		if p := find(docs, "PodDisruptionBudget", serviceName+"-"+c); p == nil || dig(p, "spec")["minAvailable"] != 1 {
			t.Errorf("%s PDB minAvailable 1 missing", c)
		}
	}
	if _, ok := dig(find(docs, "Deployment", serviceName+"-worker"), "spec")["replicas"]; !ok {
		t.Error("worker: fixed replicas (one active by advisory lock)")
	}
	api := find(docs, "HorizontalPodAutoscaler", serviceName+"-api")
	if api == nil || dig(api, "spec")["minReplicas"] != 2 || dig(api, "spec")["maxReplicas"] != 4 {
		t.Errorf("api HPA 2–4: %v", api)
	}
	ing := find(docs, "HorizontalPodAutoscaler", serviceName+"-ingest")
	if ing == nil || dig(ing, "spec")["maxReplicas"] != 6 ||
		!strings.Contains(jsonOf(dig(ing, "spec")["metrics"]), "commercial_usage_metering_ingest_lag_seconds") {
		t.Errorf("ingest HPA 2–6 on ingest lag: %v", ing)
	}
	keda := render(t, "values-prod.yaml", "--set", "ingest.autoscaling.mode=keda",
		"--set", "ingest.autoscaling.keda.queueURL=https://sqs.ap-south-1.amazonaws.com/123456789012/gateway-usage-q")
	if find(keda, "ScaledObject", serviceName+"-ingest") == nil || find(keda, "HorizontalPodAutoscaler", serviceName+"-ingest") != nil {
		t.Error("keda mode: a ScaledObject and no chart HPA for ingest")
	}
	if out, err := helmTemplate("values-prod.yaml", true, "--set", "ingest.autoscaling.mode=cpu"); err == nil || !strings.Contains(string(out), "ingest.autoscaling.mode") {
		t.Errorf("an unknown ingest scaling mode must fail: %s", out)
	}
}

// Staging and prod refuse to render without the pipeline's account values,
// with a policy off, or with the production finance bucket outside prod.
func TestRenderGuards(t *testing.T) {
	for _, c := range []struct {
		overlay string
		extra   []string
		pipe    bool
		msg     string
	}{
		{"values-staging.yaml", nil, false, "IRSA role ARN"},
		{"values-prod.yaml", []string{"--set", "networkPolicy.postgresCIDRs=null"}, true, "postgresCIDRs"},
		{"values-prod.yaml", []string{"--set", "istio.authorizationPolicy.enabled=false"}, true, "istio.authorizationPolicy.enabled must be true"},
		{"values-prod.yaml", []string{"--set", "mesh.inject=false"}, true, "mesh.inject must be true"},
		{"values-staging.yaml", []string{"--set", "env.RECON_SOURCE_BUCKET=finance-bedrock-reconciliation"}, true, "production finance bucket"},
		{"values-prod.yaml", []string{"--set-string", "serviceAccount.annotations.eks\\.amazonaws\\.com/role-arn=arn:aws:iam::000000000000:role/x"}, true, "placeholder account"},
		// The operator routes must be JWT-protected at the gateway (LLD §10.4).
		{"values-prod.yaml", []string{"--set", "gateway.operator.jwt.issuer="}, true, "gateway.operator.jwt.issuer and jwksURI must be set"},
		{"values-staging.yaml", []string{"--set", "gateway.operator.jwt.jwksURI="}, true, "gateway.operator.jwt.issuer and jwksURI must be set"},
		// The dev-only interim Entitlements token is not admitted outside dev (D-4).
		{"values-prod.yaml", []string{"--set", "externalSecret.optionalKeys[0]=ENTITLEMENTS_SERVICE_TOKEN"}, true, "ENTITLEMENTS_SERVICE_TOKEN"},
		{"values-staging.yaml", []string{"--set", "optionalSecretKeys.api[0]=ENTITLEMENTS_SERVICE_TOKEN"}, true, "optionalSecretKeys.api references ENTITLEMENTS_SERVICE_TOKEN"},
	} {
		out, err := helmTemplate(c.overlay, c.pipe, c.extra...)
		if err == nil || !strings.Contains(string(out), c.msg) {
			t.Errorf("%s %v: want a render failure mentioning %q, got %v\n%s", c.overlay, c.extra, c.msg, err, out)
		}
	}
	if _, err := helmTemplate("values-dev.yaml", false); err != nil {
		t.Errorf("dev renders without the pipeline values: %v", err)
	}
	// With the issuer and JWKS URI the operator route carries the JWT provider.
	docs := render(t, "values-prod.yaml")
	op := find(docs, "SecurityPolicy", serviceName+"-operator")
	if op == nil || !strings.Contains(jsonOf(dig(op, "spec")), "idp.example.invalid") {
		t.Errorf("operator SecurityPolicy lacks the JWT provider: %v", op)
	}
}

// Production hardening of the workloads: the image is pinned by digest as the
// release pipeline passes it, the api's grace period covers its drain, the Go
// runtime is bounded by the memory limit, probes do not kill a slow start, and
// replicas spread across nodes as well as zones.
func TestProductionHardening(t *testing.T) {
	pinned := "1.2.3@sha256:" + strings.Repeat("a", 64)
	docs := render(t, "values-prod.yaml", "--set", "image.tag="+pinned)
	memlimit := map[string]string{"api": "204MiB", "ingest": "307MiB", "worker": "204MiB"} // 80 % of 256Mi, 384Mi, 256Mi
	for c, want := range memlimit {
		d := find(docs, "Deployment", serviceName+"-"+c)
		pod := podTemplate(d)
		ctr := containers(pod)[0]
		if got, _ := ctr["image"].(string); !strings.HasSuffix(got, ":"+pinned) {
			t.Errorf("%s image %q does not carry the digest-pinned tag", c, got)
		}
		env, _ := envOf(ctr)
		if env["GOMEMLIMIT"] != want {
			t.Errorf("%s GOMEMLIMIT = %q, want %q", c, env["GOMEMLIMIT"], want)
		}
		if dig(ctr, "startupProbe", "httpGet")["path"] != "/livez" || dig(ctr, "startupProbe")["failureThreshold"] != 60 {
			t.Errorf("%s startupProbe: %v", c, ctr["startupProbe"])
		}
		keys := map[string]bool{}
		for _, tsc := range list(dig(pod, "spec"), "topologySpreadConstraints") {
			keys[tsc["topologyKey"].(string)] = true
		}
		if !keys["topology.kubernetes.io/zone"] || !keys["kubernetes.io/hostname"] {
			t.Errorf("%s topologySpreadConstraints %v: want zone and hostname", c, keys)
		}
	}
	// preStop 5 s + HTTP drain 30 s + consumers, runners and pool close 10 s: 75 s.
	if got := dig(podTemplate(find(docs, "Deployment", serviceName+"-api")), "spec")["terminationGracePeriodSeconds"]; got != 75 {
		t.Errorf("api terminationGracePeriodSeconds = %v, want 75", got)
	}
}

// LLD §13.1, §5.3: UM-T1 on the tenant route and UM-O1 to UM-O7 on the
// operator route, each an anchored path with its method; nothing else.
func TestHTTPRoutes(t *testing.T) {
	docs := render(t, "values-prod.yaml")
	matches := func(name string) []string {
		var out []string
		for _, r := range list(dig(find(docs, "HTTPRoute", name), "spec"), "rules") {
			for _, m := range list(r, "matches") {
				out = append(out, m["method"].(string)+" "+dig(m, "path")["value"].(string))
			}
		}
		sort.Strings(out)
		return out
	}
	if got, w := matches(serviceName+"-tenant"), []string{"GET ^/api/v1/tenants/[^/]+/usage$"}; !reflect.DeepEqual(got, w) {
		t.Errorf("tenant route: %v", got)
	}
	w := []string{
		"GET ^/api/v1/operator/tenants/[^/]+/usage$",
		"GET ^/api/v1/operator/usage/reconciliation-runs/[^/]+$",
		"GET ^/api/v1/operator/usage/reports/trial-usage$",
		"GET ^/api/v1/operator/usage/sync-drift$",
		"POST ^/api/v1/operator/tenants/[^/]+/usage/corrections$",
		"POST ^/api/v1/operator/tenants/[^/]+/usage/limit-sync$",
		"POST ^/api/v1/operator/usage/reconciliation-runs$",
	}
	if got := matches(serviceName + "-operator"); !reflect.DeepEqual(got, w) {
		t.Errorf("operator route:\n got %v\nwant %v", got, w)
	}
	for _, m := range append(matches(serviceName+"-operator"), matches(serviceName+"-tenant")...) {
		if _, err := regexp.Compile(strings.SplitN(m, " ", 2)[1]); err != nil {
			t.Errorf("bad regex %q: %v", m, err)
		}
	}
	jwt := render(t, "values-prod.yaml", "--set", "gateway.operator.jwt.issuer=https://kc/realms/platform",
		"--set", "gateway.operator.jwt.jwksURI=https://kc/realms/platform/certs")
	if !strings.Contains(jsonOf(find(jwt, "SecurityPolicy", serviceName+"-operator")), `"name":"platform"`) {
		t.Error("operator SecurityPolicy: the platform JWT provider once configured")
	}
}

// LLD §11.3: the alert set, each with a severity and a runbook that exists. FeedSilent needs the AI team's Gateway metric.
func TestAlerts(t *testing.T) {
	alerts := func(extra ...string) (map[string]bool, []map[string]any) {
		pr := find(render(t, "values-prod.yaml", extra...), "PrometheusRule", serviceName)
		names := map[string]bool{}
		var all []map[string]any
		for _, g := range list(dig(pr, "spec"), "groups") {
			for _, r := range list(g, "rules") {
				names[r["alert"].(string)] = true
				all = append(all, r)
			}
		}
		return names, all
	}
	names, rules := alerts()
	want := []string{
		"UsageMeteringLimitPropagationSlow", "UsageMeteringLimitVersionDrift", "UsageMeteringLimitRenderFailing",
		"UsageMeteringTokenCeilingMismatch", "UsageMeteringTokenCeilingMissing", "UsageMeteringIngestLag",
		"UsageMeteringPeriodOverdue", "UsageMeteringRestoreHeld", "UsageMeteringAddonSettlementFailed",
		"UsageMeteringEntitlementsClientError", "UsageMeteringReconciliationDelta", "UsageMeteringContentInFeed",
		"UsageMeteringPartitionMissing", "UsageMeteringDLQNotEmpty", "UsageMeteringOutboxBacklog",
		"UsageMeteringCronJobFailed", "UsageMeteringCronJobStale", "UsageMeteringReplicasUnavailable", "UsageMeteringWorkerNoLeader",
	}
	for _, a := range want {
		if !names[a] {
			t.Errorf("alert %s missing", a)
		}
	}
	// The api's settings stay on the api (INTERNAL_READ_PRINCIPALS,
	// SETTLEMENT_CALLER_PRINCIPAL, the queue-depth sampler).
	docs := render(t, "values-prod.yaml")
	apiEnv, _ := envOf(containers(podTemplate(find(docs, "Deployment", serviceName+"-api")))[0])
	workerEnv, _ := envOf(containers(podTemplate(find(docs, "Deployment", serviceName+"-worker")))[0])
	if apiEnv["SQS_QUEUE_DEPTH_INTERVAL"] == "" || apiEnv["SETTLEMENT_CALLER_PRINCIPAL"] == "" || workerEnv["SETTLEMENT_CALLER_PRINCIPAL"] != "" {
		t.Errorf("api-only env: api %v, worker %v", apiEnv, workerEnv)
	}
	if names["UsageMeteringFeedSilent"] {
		t.Error("FeedSilent renders only with prometheusRule.gatewayTrafficExpr")
	}
	if n, _ := alerts("--set", "prometheusRule.gatewayTrafficExpr=sum(rate(x[5m]))"); !n["UsageMeteringFeedSilent"] {
		t.Error("FeedSilent with a Gateway traffic expression")
	}
	root := filepath.Join(chartDir(), "..", "..")
	runbook := regexp.MustCompile(`docs/runbooks/[A-Za-z0-9-]+\.md`)
	for _, r := range rules {
		labels, _ := r["labels"].(map[string]any)
		if labels["severity"] == nil || labels["sev"] == nil {
			t.Errorf("%v: severity and sev labels", r["alert"])
		}
		// Our own series carry the const label service="…"; kube-state-metrics
		// series (the workload-health group) are scoped by workload name instead.
		expr := r["expr"].(string)
		if !strings.Contains(expr, `service="commercial-usage-metering"`) && !strings.Contains(expr, "commercial-usage-metering-") {
			t.Errorf("%v: expression not scoped to the service: %v", r["alert"], r["expr"])
		}
		links := runbook.FindAllString(jsonOf(r["annotations"]), -1)
		if len(links) == 0 {
			t.Errorf("%v links no runbook", r["alert"])
		}
		for _, p := range links {
			if _, err := os.Stat(filepath.Join(root, p)); err != nil {
				t.Errorf("%v links %s, which does not exist", r["alert"], p)
			}
		}
	}
}

// LLD §11.2: the ServiceMonitor scrapes the api, ingest and worker metrics
// Services, never a CronJob.
func TestServiceMonitor(t *testing.T) {
	docs := render(t, "values-prod.yaml")
	sel := dig(find(docs, "ServiceMonitor", serviceName), "spec", "selector", "matchLabels")
	var scraped []string
	for _, s := range ofKind(docs, "Service") {
		labels := dig(s, "metadata", "labels")
		ok := true
		for k, v := range sel {
			if labels[k] != v {
				ok = false
			}
		}
		if ok {
			scraped = append(scraped, labels["app.kubernetes.io/component"].(string))
		}
	}
	sort.Strings(scraped)
	if !reflect.DeepEqual(scraped, []string{"api", "ingest", "worker"}) {
		t.Errorf("scraped components = %v", scraped)
	}
}
