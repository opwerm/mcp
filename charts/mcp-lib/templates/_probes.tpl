{{/*
Probes of the server's own container, on its ops port named "ops". Both ask
/healthz, which asks no dependency: a restart repairs none, and the proxy's
readiness already covers the issuer.

Takes a dict, or nothing:
  startup   true for a server whose first start does slow work (up to 300 s)
*/}}
{{- define "mcp-lib.opsProbes" -}}
{{- if and . .startup -}}
startupProbe:
  httpGet: {path: /healthz, port: ops}
  periodSeconds: 10
  failureThreshold: 30
{{ end -}}
livenessProbe:
  httpGet: {path: /healthz, port: ops}
  initialDelaySeconds: 5
  periodSeconds: 20
readinessProbe:
  httpGet: {path: /healthz, port: ops}
  initialDelaySeconds: 3
  periodSeconds: 10
{{- end -}}
