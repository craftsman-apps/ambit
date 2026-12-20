{{/* The names that the values give to Secrets that Ambit uses (certificates, database and ClickHouse passwords, the OAuth Secrets, the
GitOps key, the notification address). The console and the controller refuse a Server whose environment takes a value from one of
them (AMBIT_OWN_SECRETS; the names that Ambit makes itself are in api/v1alpha1/own_secrets.go). The Secrets that an installer
points the subcharts at through env or extra volumes (toolhive-operator.operator.volumes, agentgateway.controller.extraVolumes) are listed too. A new value that names a Secret is added
here; internal/identity/chart_ownsecrets_test.go fails when one is missing. Keys may be missing (helm upgrade --reuse-values). */}}
{{- define "ambit.ownSecrets" -}}
{{- $v := .Values -}}
{{- $ch := (((($v.evidence | default dict).clickhouse | default dict).external) | default dict) -}}
{{- $ex := (((($v.evidence | default dict).export | default dict).otlp) | default dict) -}}
{{- $vk := (((($v.limits | default dict).valkey | default dict).external) | default dict) -}}
{{- $oa := $v.oauth | default dict -}}
{{- $names := list
    "ambit-valkey"
    ($v.console | default dict).caBundleSecret
    ((($v.gateway | default dict).tls) | default dict).certificateSecret
    ((($v.frontDoor | default dict).tls) | default dict).certificateSecret
    $ch.passwordSecret $ch.caSecret (($ch.collector | default dict).passwordSecret)
    (($ex.tls) | default dict).caSecret
    ((($v.capture | default dict).clickhouse) | default dict).passwordSecret
    ((($v.notifications | default dict).webhook) | default dict).existingSecret
    ((($v.gitops | default dict).github) | default dict).privateKeySecret
    $vk.passwordSecret $vk.caSecret
    ((($oa.database | default dict).dsnSecret) | default dict).name
    ((($oa.database | default dict).caSecret) | default dict).name
    (((($oa.hydra | default dict).systemSecret)) | default dict).name
    ((($oa.signIn | default dict).clientSecret) | default dict).name
    ($oa.signIn | default dict).caSecret
    (($oa.cookieSecret) | default dict).name -}}
{{- range ($ex.headers | default list) }}{{ $names = append $names .secret }}{{ end -}}
{{- range (($v.dex | default dict).envVars | default list) }}{{ $names = append $names (((.valueFrom | default dict).secretKeyRef | default dict).name) }}{{ end -}}
{{- range ((((index $v "toolhive-operator" | default dict).operator) | default dict).env | default list) }}{{ $names = append $names (((.valueFrom | default dict).secretKeyRef | default dict).name) }}{{ end -}}
{{- range $k, $e := ((((($v.agentgateway | default dict).controller) | default dict)).extraEnv | default dict) }}{{ if kindIs "map" $e }}{{ $names = append $names ((($e.valueFrom | default dict).secretKeyRef | default dict).name) }}{{ end }}{{ end -}}
{{- /* Extra volumes of the subcharts: a Secret volume, a projected volume with a Secret source, and the volume types that hand a Secret to a node plugin. */ -}}
{{- $th := (index $v "toolhive-operator" | default dict).operator | default dict -}}
{{- $ag := ($v.agentgateway | default dict).controller | default dict -}}
{{- range (concat ($th.volumes | default list) ($ag.extraVolumes | default list)) }}
{{- $vol := . | default dict -}}
{{- $names = append $names (($vol.secret | default dict).secretName) -}}
{{- range ((($vol.projected | default dict).sources) | default list) }}{{ $names = append $names ((((. | default dict).secret) | default dict).name) }}{{ end -}}
{{- $names = append $names ((($vol.csi | default dict).nodePublishSecretRef | default dict).name) -}}
{{- $names = append $names (($vol.azureFile | default dict).secretName) -}}
{{- range (list "flexVolume" "cephfs" "rbd" "iscsi" "cinder" "scaleIO" "storageos") }}{{ $names = append $names ((((index $vol .) | default dict).secretRef | default dict).name) }}{{ end -}}
{{- end -}}
{{- $out := list -}}
{{- range $names }}{{ if . }}{{ $out = append $out (toString .) }}{{ end }}{{ end -}}
{{- $out | uniq | sortAlpha | join "," -}}
{{- end -}}
