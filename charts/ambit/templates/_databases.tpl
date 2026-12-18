{{/* evidence.retention as the collector and the console read it: null, "" and 0 keep everything (the value 0); anything else as written. */}}
{{- define "ambit.evidence.retention" -}}
{{- $r := ternary "" (toString .Values.evidence.retention) (kindIs "invalid" .Values.evidence.retention) -}}
{{- if or (eq $r "") (eq $r "0") }}0{{ else }}{{ $r }}{{ end -}}
{{- end -}}
{{/* Where ClickHouse and Valkey are: the chart's own, or external ones (evidence.clickhouse.external,
limits.valkey.external). */}}
{{- define "ambit.clickhouse.external" -}}{{ if .Values.evidence.clickhouse.external.host }}true{{ end }}{{- end -}}
{{- define "ambit.clickhouse.http" -}}
{{- with .Values.evidence.clickhouse.external -}}
{{- if .host }}{{ .host }}:{{ .httpPort }}{{ else }}ambit-clickhouse:8123{{ end -}}
{{- end -}}
{{- end -}}
{{- define "ambit.clickhouse.native" -}}
{{- with .Values.evidence.clickhouse.external -}}
{{- if .host }}tcp://{{ .host }}:{{ .nativePort }}?dial_timeout=10s{{ if .tls }}&secure=true{{ end }}{{ else }}tcp://ambit-clickhouse:9000?dial_timeout=10s{{ end -}}
{{- end -}}
{{- end -}}
{{- define "ambit.clickhouse.passwordSecret" -}}
{{- with .Values.evidence.clickhouse.external -}}
{{- if .host }}{{ required "evidence.clickhouse.external.passwordSecret is required with an external ClickHouse" .passwordSecret }}{{ else }}ambit-clickhouse{{ end -}}
{{- end -}}
{{- end -}}
{{/* The collector's ClickHouse user and its password Secret. Bundled: the user ambit_collector that the console makes (it can only insert),
with the Secret ambit-otel-collector-clickhouse (key password; key ready is the gate). External: the same user and Secret as the console
(evidence.clickhouse.external.user and .passwordSecret) unless evidence.clickhouse.external.collector.user is set; then that user and
collector.passwordSecret, which the customer made (docs/install.md). */}}
{{- define "ambit.clickhouse.collectorUser" -}}
{{- with .Values.evidence.clickhouse.external -}}
{{- if .host }}{{ (.collector | default dict).user | default .user | default "ambit" }}{{ else }}ambit_collector{{ end -}}
{{- end -}}
{{- end -}}
{{- define "ambit.clickhouse.collectorSeparate" -}}{{ with .Values.evidence.clickhouse.external }}{{ if and .host (.collector | default dict).user }}true{{ end }}{{ end }}{{- end -}}
{{- define "ambit.clickhouse.collectorPasswordSecret" -}}
{{- with .Values.evidence.clickhouse.external -}}
{{- if and .host (.collector | default dict).user }}{{ required "evidence.clickhouse.external.collector.passwordSecret is required with evidence.clickhouse.external.collector.user" .collector.passwordSecret }}
{{- else if and .host (.collector | default dict).passwordSecret }}{{ fail "evidence.clickhouse.external.collector.passwordSecret is set without evidence.clickhouse.external.collector.user: set the user too (the collector then uses both), or remove collector.passwordSecret (the collector then uses external.user and external.passwordSecret)" }}
{{- else if .host }}{{ required "evidence.clickhouse.external.passwordSecret is required with an external ClickHouse" .passwordSecret }}
{{- else }}ambit-otel-collector-clickhouse{{ end -}}
{{- end -}}
{{- end -}}
{{- define "ambit.valkey.address" -}}
{{- .Values.limits.valkey.external.address | default "ambit-valkey:6379" -}}
{{- end -}}
{{/* A CA is mounted only for an external database reached over TLS (the exporter turns TLS on whenever
it has a CA file, whatever the endpoint says). */}}
{{- define "ambit.clickhouse.ca" -}}{{ with .Values.evidence.clickhouse.external }}{{ if and .host .tls .caSecret }}{{ .caSecret }}{{ end }}{{ end }}{{- end -}}
{{- define "ambit.valkey.ca" -}}{{ with .Values.limits.valkey.external }}{{ if and .address .tls .caSecret }}{{ .caSecret }}{{ end }}{{ end }}{{- end -}}

{{/* "true" when evidence.export.otlp.enabled (the key may be missing: helm upgrade --reuse-values from an older release). */}}
{{- define "ambit.export.enabled" -}}{{ with (.Values.evidence).export }}{{ with .otlp }}{{ if .enabled }}true{{ end }}{{ end }}{{ end }}{{- end -}}
{{- /* The OTTL test "this value is a string, a number or a boolean" (a map, bytes, a list and an empty value are not): the argument is the OTTL path. */}}
{{- define "ambit.export.scalar" -}}IsString({{ . }}) or IsBool({{ . }}) or IsInt({{ . }}) or IsDouble({{ . }}){{- end -}}
{{- /* The OTTL test "this value is a double that is not finite" (NaN, +infinity or -infinity): the argument is the OTTL path. NaN is the only value that is not equal to itself. */}}
{{- define "ambit.export.nonfinite" -}}IsDouble({{ . }}) and ({{ . }} != {{ . }} or {{ . }} > 1.7976931348623157e308 or {{ . }} < -1.7976931348623157e308){{- end -}}
