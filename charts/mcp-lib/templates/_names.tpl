{{/* Names and labels. Each takes the root context. */}}

{{- define "mcp-lib.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{/* Not release-chart when the release already carries the chart's name:
     mail-mcp-mail-mcp is a backend that a route naming mail-mcp never finds. */}}
{{- define "mcp-lib.fullname" -}}
{{- if .Values.fullnameOverride -}}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- $name := default .Chart.Name .Values.nameOverride -}}
{{- if contains $name .Release.Name -}}
{{- .Release.Name | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-%s" .Release.Name $name | trunc 63 | trimSuffix "-" -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{- define "mcp-lib.labels" -}}
app.kubernetes.io/name: {{ include "mcp-lib.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" }}
{{- end -}}

{{- define "mcp-lib.selectorLabels" -}}
app.kubernetes.io/name: {{ include "mcp-lib.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}
