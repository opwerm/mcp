{{/*
The Service: the proxies' ports, and whatever else is meant to be reached.
Never the server's MCP port (loopback) or its ops port (the kubelet's).

Takes a dict: root, ports (list of {name, port}; name is also the target port).
*/}}
{{- define "mcp-lib.service" -}}
apiVersion: v1
kind: Service
metadata:
  name: {{ include "mcp-lib.fullname" .root }}
  labels: {{- include "mcp-lib.labels" .root | nindent 4 }}
spec:
  type: {{ .root.Values.service.type }}
  ports:
    {{- range .ports }}
    - name: {{ .name }}
      port: {{ int .port }}
      targetPort: {{ .name }}
      protocol: TCP
    {{- end }}
  selector: {{- include "mcp-lib.selectorLabels" .root | nindent 4 }}
{{- end -}}
