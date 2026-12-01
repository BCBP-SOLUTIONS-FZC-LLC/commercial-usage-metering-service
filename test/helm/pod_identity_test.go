//go:build helm

// Package helm_test pins chart rules that helm-check.sh cannot see.
//
// Pod identity (LLD §13.1): every pod template, in every environment overlay,
// runs as ServiceAccount commercial-usage-metering and carries
// app.kubernetes.io/name: commercial-usage-metering, and names its workload
// with app.kubernetes.io/component. Entitlements' and Audit Log's
// NetworkPolicies and AuthorizationPolicies match on exactly these, and drop a
// pod with any other name label at L4.
//
// Run: make helm-access-check (or go test -tags=helm ./test/helm/...).
// Needs the helm binary on PATH.
package helm_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"gopkg.in/yaml.v3"
)

const (
	releaseName = "commercial-usage-metering"
	namespace   = "commercial"
	serviceName = "commercial-usage-metering"
)

// pipelineValues stands in for what the deploy pipeline sets (IRSA role,
// Postgres CIDRs). Base (APP_ENV prod), staging and prod refuse to render
// without it; dev does not need it.
func pipelineValues() string {
	return filepath.Join(chartDir(), "..", "..", "test", "helm", "testdata", "values-pipeline.yaml")
}

func chartDir() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..", "deploy", "helm")
}

// helmTemplate runs helm template for an overlay, with the pipeline values
// unless pipeline is false, plus extra arguments.
func helmTemplate(overlay string, pipeline bool, extra ...string) ([]byte, error) {
	args := []string{"template", releaseName, chartDir(), "--namespace", namespace, "--set", "image.tag=ci-check"}
	if overlay != "" {
		args = append(args, "-f", filepath.Join(chartDir(), overlay))
	}
	if pipeline {
		args = append(args, "-f", pipelineValues())
	}
	args = append(args, extra...)
	return exec.CommandContext(context.Background(), "helm", args...).CombinedOutput()
}

// render renders an overlay as the pipeline would (pipeline values on top,
// except for dev) plus extra arguments, and decodes every document.
func render(t *testing.T, overlay string, extra ...string) []map[string]any {
	t.Helper()
	out, err := helmTemplate(overlay, overlay != "values-dev.yaml", extra...)
	if err != nil {
		t.Fatalf("helm template %s %v: %v\n%s", overlay, extra, err, out)
	}
	var docs []map[string]any
	dec := yaml.NewDecoder(bytes.NewReader(out))
	for {
		var doc map[string]any
		if err := dec.Decode(&doc); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			t.Fatalf("decode rendered yaml: %v", err)
		}
		if doc != nil {
			docs = append(docs, doc)
		}
	}
	return docs
}

// find returns the rendered document of a kind and name, or nil.
func find(docs []map[string]any, kind, name string) map[string]any {
	for _, d := range docs {
		if d["kind"] == kind && dig(d, "metadata")["name"] == name {
			return d
		}
	}
	return nil
}

// ofKind returns every rendered document of a kind.
func ofKind(docs []map[string]any, kind string) []map[string]any {
	var out []map[string]any
	for _, d := range docs {
		if d["kind"] == kind {
			out = append(out, d)
		}
	}
	return out
}

// list returns m[key] as a slice of maps (nil when absent).
func list(m map[string]any, key string) []map[string]any {
	raw, _ := m[key].([]any)
	out := make([]map[string]any, 0, len(raw))
	for _, r := range raw {
		if mm, ok := r.(map[string]any); ok {
			out = append(out, mm)
		}
	}
	return out
}

// strs returns m[key] as a slice of strings.
func strs(m map[string]any, key string) []string {
	raw, _ := m[key].([]any)
	out := make([]string, 0, len(raw))
	for _, r := range raw {
		out = append(out, fmt.Sprint(r))
	}
	return out
}

func dig(m map[string]any, path ...string) map[string]any {
	cur := m
	for _, p := range path {
		next, ok := cur[p].(map[string]any)
		if !ok {
			return nil
		}
		cur = next
	}
	return cur
}

// podTemplate returns the pod template spec of a workload, or nil.
func podTemplate(doc map[string]any) map[string]any {
	switch doc["kind"] {
	case "Deployment", "StatefulSet", "DaemonSet", "Job":
		return dig(doc, "spec", "template")
	case "CronJob":
		return dig(doc, "spec", "jobTemplate", "spec", "template")
	}
	return nil
}

func TestEveryPodHasServiceIdentity(t *testing.T) {
	for _, overlay := range []string{"", "values-dev.yaml", "values-staging.yaml", "values-prod.yaml"} {
		t.Run("base+"+overlay, func(t *testing.T) {
			pods := 0
			for _, doc := range render(t, overlay) {
				tpl := podTemplate(doc)
				if tpl == nil {
					continue
				}
				pods++
				name := dig(doc, "metadata")["name"]
				labels := dig(tpl, "metadata", "labels")
				if got := labels["app.kubernetes.io/name"]; got != serviceName {
					t.Errorf("%s %v: app.kubernetes.io/name = %v, want %s", doc["kind"], name, got, serviceName)
				}
				if c, _ := labels["app.kubernetes.io/component"].(string); c == "" {
					t.Errorf("%s %v: missing app.kubernetes.io/component", doc["kind"], name)
				}
				if got := dig(tpl, "spec")["serviceAccountName"]; got != serviceName {
					t.Errorf("%s %v: serviceAccountName = %v, want %s", doc["kind"], name, got, serviceName)
				}
			}
			if pods == 0 {
				t.Fatal("no pod templates rendered")
			}
		})
	}
}

func TestServiceAccountNameIsFixed(t *testing.T) {
	for _, doc := range render(t, "") {
		if doc["kind"] == "ServiceAccount" {
			if got := dig(doc, "metadata")["name"]; got != serviceName {
				t.Fatalf("ServiceAccount name = %v, want %s", got, serviceName)
			}
			return
		}
	}
	t.Fatal("no ServiceAccount rendered")
}

// The migrate Job (LLD §4.4): a post-install / pre-upgrade hook without an
// Istio sidecar (it would keep the Job alive). The ServiceAccount is a normal
// release resource, never a hook: Helm would delete and recreate a hook SA on
// every upgrade (new UID) and leave it behind on uninstall.
func TestMigrateJobHookAndServiceAccountIsNotAHook(t *testing.T) {
	var job, sa map[string]any
	for _, doc := range render(t, "values-prod.yaml") {
		switch {
		case doc["kind"] == "Job" && dig(doc, "metadata")["name"] == serviceName+"-migrate":
			job = doc
		case doc["kind"] == "ServiceAccount":
			sa = doc
		}
	}
	if job == nil || sa == nil {
		t.Fatalf("migrate Job and ServiceAccount must both render (job=%v sa=%v)", job != nil, sa != nil)
	}
	if got := dig(job, "metadata", "annotations")["helm.sh/hook"]; got != "post-install,pre-upgrade" {
		t.Errorf("migrate hook = %v, want post-install,pre-upgrade", got)
	}
	if a := dig(sa, "metadata", "annotations"); a != nil {
		if _, hook := a["helm.sh/hook"]; hook {
			t.Errorf("the ServiceAccount must not be a hook: %v", a)
		}
	}
	if got := dig(job, "spec", "template", "metadata", "annotations")["sidecar.istio.io/inject"]; got != "false" {
		t.Errorf("migrate pod sidecar injection = %v, want \"false\"", got)
	}
}
