{{/* The agentgateway controller's pod name label: the subchart's name (nameOverride, else the chart name), cut as the subchart cuts it.
The network policies of Dex and Hydra select the controller with it. */}}
{{- define "ambit.agentgateway.name" -}}
{{- (.Values.agentgateway | default dict).nameOverride | default "agentgateway" | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{/* "true" (else empty) when the agentgateway subchart renders its RBAC. The subchart reads rbac.create as a truth value: only the
boolean false (or an empty value) turns the RBAC off, so the string "false" keeps it on. An unset value is the subchart's default (true).
Used by the release namespace check (keys/admission.yaml) and the notes (NOTES.txt). */}}
{{- define "ambit.agentgateway.rbacOn" -}}
{{- $r := (.Values.agentgateway | default dict).rbac | default dict -}}
{{- if or (kindIs "invalid" $r.create) $r.create }}true{{ end -}}
{{- end -}}

{{/* "true" (else empty) when the subchart binds its deployer role in every namespace: its RBAC is on, it makes the service account
(without the account it renders no binding), and agentgateway.rbac.gatewayNamespaces is empty or not set. */}}
{{- define "ambit.agentgateway.writesEverywhere" -}}
{{- $a := .Values.agentgateway | default dict -}}
{{- $sa := $a.serviceAccount | default dict -}}
{{- if and (include "ambit.agentgateway.rbacOn" .) (or (kindIs "invalid" $sa.create) $sa.create) (not ($a.rbac | default dict).gatewayNamespaces) }}true{{ end -}}
{{- end -}}
