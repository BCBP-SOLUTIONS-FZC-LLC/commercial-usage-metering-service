{{/*
The name is fixed, not overridable: the ServiceAccount and the
app.kubernetes.io/name pod label must be exactly "commercial-usage-metering"
on every pod (LLD §13.1). Other teams' NetworkPolicies and AuthorizationPolicies
(Entitlements, Audit Log) match on them.
*/}}
{{- define "usage.name" -}}
commercial-usage-metering
{{- end }}

{{/* Common labels for every resource. */}}
{{- define "usage.labels" -}}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
app.kubernetes.io/name: {{ include "usage.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/part-of: commercial
{{- if .Chart.AppVersion }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
{{- end }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{/*
Selector labels for one workload. Workloads are told apart by
app.kubernetes.io/component, never by name (LLD §13.1).
Usage: include "usage.selectorLabels" (dict "ctx" . "component" "api")
*/}}
{{- define "usage.selectorLabels" -}}
app.kubernetes.io/name: {{ include "usage.name" .ctx }}
app.kubernetes.io/instance: {{ .ctx.Release.Name }}
app.kubernetes.io/component: {{ .component }}
{{- end }}

{{- define "usage.image" -}}
{{ .Values.image.repository }}:{{ .Values.image.tag | default .Chart.AppVersion }}
{{- end }}

{{/* GOMEMLIMIT for a container: 80 % of its memory limit, in MiB, so the Go
     runtime collects before the kernel OOM-kills the pod. Understands Mi and
     Gi limits; anything else renders nothing (no GOMEMLIMIT). */}}
{{- define "usage.goMemLimit" -}}
{{- $m := toString . -}}
{{- if regexMatch "^[0-9]+Mi$" $m -}}
{{- div (mul (trimSuffix "Mi" $m | int) 80) 100 }}MiB
{{- else if regexMatch "^[0-9]+Gi$" $m -}}
{{- div (mul (mul (trimSuffix "Gi" $m | int) 1024) 80) 100 }}MiB
{{- end -}}
{{- end }}

{{/* The Secret every process reads (ExternalSecret target, or existingSecret). */}}
{{- define "usage.secretName" -}}
{{- .Values.existingSecret | default (include "usage.name" .) -}}
{{- end }}

{{/* The migrate hook's own Secret: only it holds the schema owner's DSN. */}}
{{- define "usage.migrateSecretName" -}}
{{- .Values.migrate.existingSecret | default (printf "%s-migrate" (include "usage.name" .)) -}}
{{- end }}

{{/* Istio sidecar (LLD §10.1): every pod outside dev, including CronJob pods,
     runs with a sidecar under the service account. Injected as a Kubernetes
     native sidecar (an init container with restartPolicy Always): ready
     before the app starts, stopped after it exits, so it never keeps a Job
     pod running. Needs Kubernetes >= 1.29 and Istio >= 1.24 (per-pod
     sidecar.istio.io/nativeSidecar), as Billing's chart. */}}
{{- define "usage.istioAnnotations" -}}
sidecar.istio.io/inject: {{ .Values.mesh.inject | quote }}
{{- if .Values.mesh.inject }}
sidecar.istio.io/nativeSidecar: "true"
{{- end }}
{{- end }}

{{- define "usage.podSecurityContext" -}}
runAsNonRoot: true
runAsUser: 65532
runAsGroup: 65532
fsGroup: 65532
seccompProfile:
  type: RuntimeDefault
{{- end }}

{{- define "usage.containerSecurityContext" -}}
allowPrivilegeEscalation: false
readOnlyRootFilesystem: true
capabilities:
  drop: ["ALL"]
{{- end }}

{{/*
Container env: the common env, the process's overrides on top, then its
secret keys (one secretKeyRef each, so a process never sees another's
credentials). optionalSecretKeys may be absent from the Secret.
Usage: include "usage.env" (dict "ctx" $ "overrides" .env "keys" .secretKeys "optional" .optionalSecretKeys "secretName" "...")
*/}}
{{- define "usage.env" -}}
{{- $ctx := .ctx -}}
{{- $env := merge (deepCopy (.overrides | default dict)) (deepCopy $ctx.Values.env) -}}
- name: SERVICE_NAME
  value: {{ include "usage.name" $ctx }}
{{- range $k := keys $env | sortAlpha }}
- name: {{ $k }}
  value: {{ get $env $k | toString | quote }}
{{- end }}
{{- range .keys }}
- name: {{ . }}
  valueFrom:
    secretKeyRef:
      name: {{ $.secretName }}
      key: {{ . }}
{{- end }}
{{- range .optional }}
- name: {{ . }}
  valueFrom:
    secretKeyRef:
      name: {{ $.secretName }}
      key: {{ . }}
      optional: true
{{- end }}
{{- end }}

{{/*
Render-time guards. Staging and prod (env.APP_ENV): the mesh, PeerAuthentication,
AuthorizationPolicy and NetworkPolicy on (LLD §10.1, §10.2), the IRSA role on
the ServiceAccount (SQS, SNS, Glue, the reconciliation bucket), and the
Postgres CIDRs set, the platform-realm JWT issuer and JWKS URI for the operator
routes when the gateway routes render, and no dev-only Entitlements token. The
deploy pipeline supplies the account values.
*/}}
{{- define "usage.validate" -}}
{{- if has (toString .Values.env.APP_ENV) (list "staging" "prod") -}}
{{- $env := .Values.env.APP_ENV -}}
{{- range $name, $on := dict "mesh.inject" .Values.mesh.inject "istio.peerAuthentication.enabled" .Values.istio.peerAuthentication.enabled "istio.authorizationPolicy.enabled" .Values.istio.authorizationPolicy.enabled "networkPolicy.enabled" .Values.networkPolicy.enabled }}
{{- if not $on }}
{{- fail (printf "APP_ENV=%s: %s must be true (LLD §10.1, §10.2); only dev may turn it off" $env $name) }}
{{- end }}
{{- end }}
{{- $role := toString (get (.Values.serviceAccount.annotations | default dict) "eks.amazonaws.com/role-arn") }}
{{- if not (regexMatch "^arn:aws:iam::[0-9]{12}:role/.+" $role) }}
{{- fail (printf "APP_ENV=%s: serviceAccount.annotations[eks.amazonaws.com/role-arn] must be the IRSA role ARN (deploy/iam/README.md); got %q" $env $role) }}
{{- end }}
{{- if contains "000000000000" $role }}
{{- fail (printf "APP_ENV=%s: the IRSA role ARN still holds the placeholder account 000000000000" $env) }}
{{- end }}
{{- if not .Values.networkPolicy.postgresCIDRs }}
{{- fail (printf "APP_ENV=%s: networkPolicy.postgresCIDRs is empty, which would admit any destination on the Postgres ports" $env) }}
{{- end }}
{{- if .Values.gateway.enabled }}
{{- if not (and .Values.gateway.operator.jwt.issuer .Values.gateway.operator.jwt.jwksURI) }}
{{- fail (printf "APP_ENV=%s: gateway.operator.jwt.issuer and jwksURI must be set (the platform-realm JWT provider for UM-O1..UM-O7, LLD §10.4); without them the operator routes rely on the gateway-wide policy and the identity headers alone. The deploy pipeline supplies them." $env) }}
{{- end }}
{{- end }}
{{- if has "ENTITLEMENTS_SERVICE_TOKEN" (.Values.externalSecret.optionalKeys | default list) }}
{{- fail (printf "APP_ENV=%s: ENTITLEMENTS_SERVICE_TOKEN in externalSecret.optionalKeys is the dev-only interim token (D-4); outside dev Entitlements admits this service by its mTLS principal" $env) }}
{{- end }}
{{- range $proc, $keys := (.Values.optionalSecretKeys | default dict) }}
{{- if has "ENTITLEMENTS_SERVICE_TOKEN" ($keys | default list) }}
{{- fail (printf "APP_ENV=%s: optionalSecretKeys.%s references ENTITLEMENTS_SERVICE_TOKEN, the dev-only interim token (D-4)" $env $proc) }}
{{- end }}
{{- end }}
{{- if and (ne $env "prod") (eq (toString .Values.env.RECON_SOURCE_BUCKET) "finance-bedrock-reconciliation") }}
{{- fail (printf "APP_ENV=%s: RECON_SOURCE_BUCKET is the production finance bucket; non-production reads its own anonymised copy (B-55)" $env) }}
{{- end }}
{{- end -}}
{{- end }}
