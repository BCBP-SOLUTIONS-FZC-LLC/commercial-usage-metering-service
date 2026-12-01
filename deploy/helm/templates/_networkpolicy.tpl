{{/* NetworkPolicy egress rules shared by the workloads (LLD §10.2). */}}
{{- define "usage.np.dns" -}}
# DNS.
- to:
    - namespaceSelector:
        matchLabels:
          kubernetes.io/metadata.name: kube-system
  ports:
    - { port: 53, protocol: UDP }
    - { port: 53, protocol: TCP }
{{- end }}

{{- define "usage.np.istiod" -}}
{{- if .Values.mesh.inject }}
# Istio sidecar: xDS and certificates from istiod.
- to:
    - namespaceSelector:
        matchLabels:
          kubernetes.io/metadata.name: {{ .Values.networkPolicy.istioNamespace }}
      podSelector:
        matchLabels:
          app: istiod
  ports:
    - { port: 15012, protocol: TCP }
{{- end }}
{{- end }}

{{- define "usage.np.postgres" -}}
{{- $np := .Values.networkPolicy }}
# RDS and PgBouncer. postgresCIDRs is required in staging and prod; empty
# (dev) means any destination on these ports.
- ports:
    - { port: {{ $np.postgresPort }}, protocol: TCP }
    - { port: {{ $np.pgbouncerPort }}, protocol: TCP }
  {{- with $np.postgresCIDRs }}
  to:
    {{- range . }}
    - ipBlock: { cidr: {{ . | quote }} }
    {{- end }}
  {{- end }}
{{- end }}

{{- define "usage.np.entitlements" -}}
{{- $np := .Values.networkPolicy }}
# Entitlements API: ENT-I1, ENT-I3.
- to:
    - namespaceSelector:
        matchLabels:
          kubernetes.io/metadata.name: {{ $np.entitlementsNamespace }}
      podSelector:
        matchLabels:
          app.kubernetes.io/name: commercial-entitlements
  ports:
    - { port: 8080, protocol: TCP }
{{- end }}

{{- define "usage.np.valkey" -}}
{{- $np := .Values.networkPolicy }}
# Rate-limit Valkey, read-only user: API counters and the ENT-D13 ceiling
# (§18.3). This service writes nothing there (USG-INV-12).
- ports:
    - { port: {{ $np.valkeyPort }}, protocol: TCP }
  {{- with $np.valkeyCIDRs }}
  to:
    {{- range . }}
    - ipBlock: { cidr: {{ . | quote }} }
    {{- end }}
  {{- end }}
{{- end }}

{{- define "usage.np.aws" -}}
{{- $np := .Values.networkPolicy }}
# AWS (SNS, SQS, Glue, S3, STS for IRSA) over HTTPS on public addresses;
# the platform narrows it further (egress gateway / ServiceEntry).
- to:
    - ipBlock:
        cidr: 0.0.0.0/0
        except: [10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16]
  ports:
    - { port: 443, protocol: TCP }
{{- with $np.awsEndpointCIDRs }}
# AWS VPC interface endpoints on private addresses.
- to:
    {{- range . }}
    - ipBlock: { cidr: {{ . | quote }} }
    {{- end }}
  ports:
    - { port: 443, protocol: TCP }
{{- end }}
{{- end }}

{{- define "usage.np.observability" -}}
# OTel collector and Pushgateway.
- to:
    - namespaceSelector:
        matchLabels:
          kubernetes.io/metadata.name: {{ .Values.networkPolicy.observabilityNamespace }}
  ports:
    - { port: 4317, protocol: TCP }
    - { port: 9091, protocol: TCP }
{{- end }}

{{- define "usage.np.metricsIngress" -}}
# Prometheus: the metrics port only.
- from:
    - namespaceSelector:
        matchLabels:
          kubernetes.io/metadata.name: {{ .Values.networkPolicy.monitoringNamespace }}
  ports:
    - { port: 9090, protocol: TCP }
{{- end }}
