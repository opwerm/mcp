{{/* Parts of a URL. Each takes the URL as a string. */}}

{{- define "mcp-lib.urlPath" -}}
{{- (urlParse .).path -}}
{{- end -}}

{{/* The host without its port. */}}
{{- define "mcp-lib.urlHost" -}}
{{- regexReplaceAll ":[0-9]+$" (urlParse .).host "" -}}
{{- end -}}

{{/* The port: the one the URL names, else from its scheme. */}}
{{- define "mcp-lib.urlPort" -}}
{{- $u := urlParse . -}}
{{- $p := regexFind ":[0-9]+$" $u.host | trimPrefix ":" -}}
{{- default (ternary "80" "443" (eq $u.scheme "http")) $p -}}
{{- end -}}
