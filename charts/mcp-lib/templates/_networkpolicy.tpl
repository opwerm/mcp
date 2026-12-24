{{/*
The pod admits the gateway on the proxies' ports and reaches DNS, HTTPS (the
issuer's signing keys) and the server's upstreams. The kubelet's probes are
not subject to a NetworkPolicy.

Reads .Values.networkPolicy (ingressFrom, egress.dns, egress.https,
extraEgress) and .Values.auth.issuerUrl. Takes a dict:
  root          the root context
  ingressPorts  ports the gateway may reach
  upstreams     optional: egress rules to what the server calls
Wrap it in `if .Values.networkPolicy.enabled`.
*/}}
{{- define "mcp-lib.networkPolicy" -}}
{{- $np := .root.Values.networkPolicy -}}
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: {{ include "mcp-lib.fullname" .root }}
  labels: {{- include "mcp-lib.labels" .root | nindent 4 }}
spec:
  podSelector:
    matchLabels: {{- include "mcp-lib.selectorLabels" .root | nindent 6 }}
  policyTypes: [Ingress, Egress]
  ingress:
    - from: {{- toYaml $np.ingressFrom | nindent 8 }}
      ports:
        {{- range .ingressPorts }}
        - port: {{ int . }}
          protocol: TCP
        {{- end }}
  egress:
    # DNS. With no peers this is port 53 to ANY destination: the cluster's
    # resolver is not a kube-system pod everywhere.
    - ports:
        - port: 53
          protocol: UDP
        - port: 53
          protocol: TCP
      {{- with $np.egress.dns }}
      to: {{- toYaml . | nindent 8 }}
      {{- end }}
    # HTTPS: the issuer sits behind addresses that change.
    - ports:
        {{- range $p := uniq (list "443" (include "mcp-lib.urlPort" .root.Values.auth.issuerUrl)) }}
        - port: {{ int $p }}
          protocol: TCP
        {{- end }}
      {{- with $np.egress.https }}
      to: {{- toYaml . | nindent 8 }}
      {{- end }}
    {{- with .upstreams }}
    {{- toYaml . | nindent 4 }}
    {{- end }}
    {{- with $np.extraEgress }}
    {{- toYaml . | nindent 4 }}
    {{- end }}
{{- end -}}
