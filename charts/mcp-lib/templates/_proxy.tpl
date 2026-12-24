{{/* Pinned by tag AND digest: the proxy checks every token, so a moved tag
     must not change what guards the server. Takes the root context. */}}
{{- define "mcp-lib.proxyImage" -}}
{{- $i := .Values.proxy.image -}}
{{- printf "%s:%s@%s" $i.repository $i.tag $i.digest -}}
{{- end -}}

{{/*
One authenticating proxy: one container per resource (a proxy handles exactly
one), the pod's only authenticated port.

Reads .Values.proxy (image, runAsUser, resources), .Values.auth.issuerUrl and
.Values.auth.scope. Takes a dict:
  root       the root context
  name       container name
  port       listen port
  portName   name of the container port, which the Service targets
  url        this resource's public URL, the audience the proxy requires
  upstream   the server's loopback URL, e.g. http://127.0.0.1:8081/mcp
  env        optional: more env entries
  preStop    optional: seconds to sleep before stopping, so the gateway drops
             the pod first (needs Kubernetes 1.30)
  periods    optional: {liveness: N, readiness: N}, probe periods in seconds
*/}}
{{- define "mcp-lib.proxyContainer" -}}
- name: {{ .name }}
  image: {{ include "mcp-lib.proxyImage" .root | quote }}
  imagePullPolicy: {{ .root.Values.proxy.image.pullPolicy }}
  securityContext:
    runAsNonRoot: true
    runAsUser: {{ .root.Values.proxy.runAsUser }}
    allowPrivilegeEscalation: false
    readOnlyRootFilesystem: true
    capabilities: {drop: ["ALL"]}
    seccompProfile: {type: RuntimeDefault}
  env:
    - name: LISTEN
      value: {{ printf ":%d" (int .port) | quote }}
    - name: UPSTREAM
      value: {{ .upstream | quote }}
    - name: ISSUER_URL
      value: {{ .root.Values.auth.issuerUrl | quote }}
    - name: RESOURCE_URL
      value: {{ .url | quote }}
    - name: SCOPE
      value: {{ .root.Values.auth.scope | quote }}
    {{- with .env }}
    {{- toYaml . | nindent 4 }}
    {{- end }}
  ports:
    - name: {{ .portName }}
      containerPort: {{ int .port }}
      protocol: TCP
  {{- with .preStop }}
  lifecycle:
    preStop:
      sleep:
        seconds: {{ . }}
  {{- end }}
  {{- $periods := .periods | default dict }}
  livenessProbe:
    httpGet: {path: /healthz, port: {{ .portName }}}
    {{- with $periods.liveness }}
    periodSeconds: {{ . }}
    {{- end }}
  # /readyz also needs the issuer's keys: a pod that cannot check a token
  # takes no traffic.
  readinessProbe:
    httpGet: {path: /readyz, port: {{ .portName }}}
    {{- with $periods.readiness }}
    periodSeconds: {{ . }}
    {{- end }}
  resources: {{- toYaml .root.Values.proxy.resources | nindent 4 }}
{{- end -}}
