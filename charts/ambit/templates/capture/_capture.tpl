{{/* A quantity such as 256Ki, 2Gi or 1048576 as a whole number of bytes (Ki, Mi, Gi, Ti only: the schema allows no other form). */}}
{{- define "ambit.capture.bytes" -}}
{{- $n := int64 (regexFind "^[0-9]+" (toString .)) -}}
{{- $u := regexFind "(Ki|Mi|Gi|Ti)$" (toString .) -}}
{{- if eq $u "Ki" }}{{ mul $n 1024 }}{{ else if eq $u "Mi" }}{{ mul $n 1048576 }}{{ else if eq $u "Gi" }}{{ mul $n 1073741824 }}{{ else if eq $u "Ti" }}{{ mul $n 1099511627776 }}{{ else }}{{ $n }}{{ end -}}
{{- end -}}
