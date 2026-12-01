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

var sharedSets = []string{"--set", "image.tag=ci-check", "--set", "existingSecret=ci-lint-skip"}

func chartDir() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..", "deploy", "helm")
}

func render(t *testing.T, overlay string) []map[string]any {
	t.Helper()
	args := []string{"template", releaseName, chartDir(), "--namespace", namespace}
	args = append(args, sharedSets...)
	if overlay != "" {
		args = append(args, "-f", filepath.Join(chartDir(), overlay))
	}
	out, err := exec.CommandContext(context.Background(), "helm", args...).Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			t.Fatalf("helm template %s: %v\n%s", overlay, err, exitErr.Stderr)
		}
		t.Fatalf("helm template %s: %v", overlay, err)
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
