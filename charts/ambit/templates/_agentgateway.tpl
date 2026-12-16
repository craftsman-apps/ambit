{{/* The agentgateway controller's pod name label: the subchart's name (nameOverride, else the chart name), cut as the subchart cuts it.
The network policies of Dex and Hydra select the controller with it. */}}
{{- define "ambit.agentgateway.name" -}}
{{- (.Values.agentgateway | default dict).nameOverride | default "agentgateway" | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{/* "true" (else empty) when the agentgateway subchart renders its RBAC. The subchart reads rbac.create as a truth value: only the
boolean false, an empty value or a missing key (a value set to null removes the subchart's default) turns it off, so the string "false"
keeps it on. The parent's .Values.agentgateway holds the subchart's defaults, so an unset value is on. Used by the release namespace
check (keys/admission.yaml), the notes (NOTES.txt) and the refusal of an empty list. */}}
{{- define "ambit.agentgateway.rbacOn" -}}
{{- if ((.Values.agentgateway | default dict).rbac | default dict).create }}true{{ end -}}
{{- end -}}

{{/* The same for serviceAccount.create: "true" (else empty) when the subchart makes its service account. Without it the subchart
renders no binding, and its controller runs as the account "default". */}}
{{- define "ambit.agentgateway.saOn" -}}
{{- if ((.Values.agentgateway | default dict).serviceAccount | default dict).create }}true{{ end -}}
{{- end -}}

{{/* "true" (else empty) when the subchart binds its deployer role in every namespace: its RBAC is on, it makes the service account
(without the account it renders no binding), and agentgateway.rbac.gatewayNamespaces is empty or not set. */}}
{{- define "ambit.agentgateway.writesEverywhere" -}}
{{- if and (include "ambit.agentgateway.rbacOn" .) (include "ambit.agentgateway.saOn" .) (not (((.Values.agentgateway | default dict).rbac | default dict).gatewayNamespaces)) }}true{{ end -}}
{{- end -}}

{{/* "true" (else empty) only for the boolean true in agentgateway.rbac.allowAllGatewayNamespaces: a string such as "false" is no opt-in. */}}
{{- define "ambit.agentgateway.allowAll" -}}
{{- $v := (((.Values.agentgateway | default dict).rbac | default dict).allowAllGatewayNamespaces) -}}
{{- if and (kindIs "bool" $v) $v }}true{{ end -}}
{{- end -}}
