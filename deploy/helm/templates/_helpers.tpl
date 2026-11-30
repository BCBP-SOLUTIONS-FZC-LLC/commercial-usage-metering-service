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
