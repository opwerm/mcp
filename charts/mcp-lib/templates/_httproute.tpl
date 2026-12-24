{{/*
ONE HTTPRoute for all resources, shipped with the Service: a route whose
backend arrives later reads BackendNotFound.

Per resource, to its proxy's Service port: its path as a prefix, the RFC 9728
metadata (the well-known segment BEFORE the path), and the other form clients
try (the segment after the path), rewritten to the first; unrewritten the
proxy would want a token for it. The gateway rewrites nothing else.

Reads .Values.httpRoute (name, parentRefs, hostnames, annotations, labels).
Takes a dict:
  root        the root context
  resources   list of {url, port, timeout (optional, MCP rule only),
              bareMetadata (optional: the metadata path also as a prefix, plus
              the bare well-known path; only for a host with ONE resource)}
  extraRules  optional: rules put first
Wrap it in `if .Values.httpRoute.enabled`.
*/}}
{{- define "mcp-lib.httpRoute" -}}
{{- $r := .root.Values.httpRoute -}}
{{- $name := include "mcp-lib.fullname" .root -}}
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: {{ default $name $r.name }}
  labels:
    {{- include "mcp-lib.labels" .root | nindent 4 }}
    {{- with $r.labels }}
    {{- toYaml . | nindent 4 }}
    {{- end }}
  {{- with $r.annotations }}
  annotations: {{- toYaml . | nindent 4 }}
  {{- end }}
spec:
  parentRefs: {{- toYaml $r.parentRefs | nindent 4 }}
  {{- with $r.hostnames }}
  hostnames: {{- toYaml . | nindent 4 }}
  {{- end }}
  rules:
    {{- with .extraRules }}
    {{- toYaml . | nindent 4 }}
    {{- end }}
    {{- range .resources }}
    {{- $path := include "mcp-lib.urlPath" .url }}
    {{- $prm := printf "/.well-known/oauth-protected-resource%s" $path }}
    {{- $backend := dict "group" "" "kind" "Service" "name" $name "port" (int .port) "weight" 1 }}
    - matches:
        - path: {type: PathPrefix, value: {{ $path }}}
      backendRefs: [{{ toJson $backend }}]
      {{- with .timeout }}
      timeouts: {request: {{ . }}}
      {{- end }}
    - matches:
        {{- if .bareMetadata }}
        - path: {type: PathPrefix, value: {{ $prm }}}
        - path: {type: Exact, value: /.well-known/oauth-protected-resource}
        {{- else }}
        - path: {type: Exact, value: {{ $prm }}}
        {{- end }}
      backendRefs: [{{ toJson $backend }}]
    - matches:
        - path: {type: Exact, value: {{ $path }}/.well-known/oauth-protected-resource}
      filters:
        - type: URLRewrite
          urlRewrite:
            path: {type: ReplaceFullPath, replaceFullPath: {{ $prm }}}
      backendRefs: [{{ toJson $backend }}]
    {{- end }}
{{- end -}}
