{{/*
Refusals shared by every chart. They guard values that are empty by default and
whose absence renders cleanly and fails later, somewhere else. A chart adds its
own beside them.

Takes a dict:
  root  the root context
  urls  the public URLs of the resources, by value name, e.g.
        (dict "auth.resourceUrl" .Values.auth.resourceUrl)
*/}}
{{- define "mcp-lib.validate" -}}
{{- $v := .root.Values -}}
{{- if not (regexMatch "^https://[^#[:space:]]+$" (toString $v.auth.issuerUrl)) -}}
{{- fail "auth.issuerUrl is required: an https URL with no fragment, exactly as it appears in a token's `iss`" -}}
{{- end -}}
{{- $paths := list -}}
{{- range $k, $u := .urls -}}
{{- if not (regexMatch "^https://[^/?#[:space:]]+/[^?#[:space:]]*[^/?#[:space:]]$" (toString $u)) -}}
{{- fail (printf "%s %q must be an https URL with a path, and no trailing slash, query or fragment: a token's `aud` must equal it byte for byte, and the route is derived from its path" $k (toString $u)) -}}
{{- end -}}
{{- $path := printf "%s/" (include "mcp-lib.urlPath" $u) -}}
{{- range $other := $paths -}}
{{- if or (hasPrefix $other $path) (hasPrefix $path $other) -}}
{{- fail (printf "the path of %s (%s) must not equal another resource's, or be inside it" $k (include "mcp-lib.urlPath" $u)) -}}
{{- end -}}
{{- end -}}
{{- $paths = append $paths $path -}}
{{- if and $v.httpRoute.enabled $v.httpRoute.hostnames (not (has (include "mcp-lib.urlHost" $u) $v.httpRoute.hostnames)) -}}
{{- fail (printf "the host of %s is not in httpRoute.hostnames: the route would not match the URL clients are told to use" $k) -}}
{{- end -}}
{{- end -}}
{{- if not (and $v.proxy.image.tag (regexMatch "^sha256:[0-9a-f]{64}$" (toString $v.proxy.image.digest))) -}}
{{- fail "proxy.image.tag and proxy.image.digest (sha256:...) are required: the proxy checks every token, so it is pinned by both" -}}
{{- end -}}
{{- if and $v.networkPolicy.enabled (not $v.networkPolicy.ingressFrom) -}}
{{- fail "networkPolicy.ingressFrom is empty, so the policy would admit nobody, the gateway included" -}}
{{- end -}}
{{- if and $v.httpRoute.enabled (not $v.httpRoute.parentRefs) -}}
{{- fail "httpRoute.parentRefs is empty, so the route would attach to no Gateway" -}}
{{- end -}}
{{- end -}}
