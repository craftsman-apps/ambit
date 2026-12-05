import { useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { getJSON, isProposed, sendJSON, useConfig, useModels, type PullRequest } from "@/api";
import { Button } from "@/components/ui/button";
import { Field, inputClass, NameField, SubmitBar, useCreateForm } from "@/components/form";
import { PullRequestNotice } from "@/components/pull-request";
import { modelProblems, savedAs } from "@/lib/forms";
import { providerName } from "@/lib/providers";

const input = inputClass;
const cloudOnly = (p: string) => p === "Bedrock" || p === "VertexAI";
const formats = ["Completions", "Messages", "Responses", "Embeddings"];
// The browser chooses the operation ID, so a retry of the same form repeats the same addition.
// getRandomValues, not randomUUID: randomUUID exists only in secure contexts, and the console may be served over http.
const newOperation = () => Array.from(crypto.getRandomValues(new Uint8Array(10)), (b) => b.toString(16).padStart(2, "0")).join("");

type Credentials = "entered" | "existing" | "cloud";
type Unfinished = { secret: string; model: string; operation: string; deleted?: boolean; pullRequest?: PullRequest & { closed: boolean; merged: boolean } };

// The keys an admin types for a provider: an API key, AWS keys (Bedrock) or a Google key file (Vertex AI). They stay
// in this component's state until sent, and the caller clears them right after.
export type KeyValues = { apiKey: string; accessKey: string; secretKey: string; sessionToken: string; googleKeyFile: string; fileName: string };
export const emptyKeys: KeyValues = { apiKey: "", accessKey: "", secretKey: "", sessionToken: "", googleKeyFile: "", fileName: "" };

export function keyBody(provider: string, v: KeyValues): Record<string, unknown> {
  if (provider === "Bedrock") return { awsKeys: { accessKey: v.accessKey, secretKey: v.secretKey, ...(v.sessionToken && { sessionToken: v.sessionToken }) } };
  if (provider === "VertexAI") return { googleKeyFile: v.googleKeyFile };
  return { apiKey: v.apiKey };
}

export const enterLabel = (provider: string) =>
  provider === "Bedrock" ? "Enter the keys here" : provider === "VertexAI" ? "Upload the key file" : "Enter the key here";

// errors: the form's mistakes by field name. Without it (the change-key form) the browser's own checks apply.
export function KeyFields({ provider, v, set, fresh, errors }: { provider: string; v: KeyValues; set: (v: KeyValues) => void; fresh?: boolean; errors?: Record<string, string> }) {
  const pre = fresh ? "New " : "";
  const secret = { className: input, type: "password", autoComplete: "off", spellCheck: false } as const;
  const req = !errors;
  if (provider === "Bedrock") return (
    <div className="grid gap-3 sm:grid-cols-2">
      <Field name="accessKey" label={`${pre}AWS access key ID`} error={errors?.accessKey}>{(p) => <input {...p} {...secret} value={v.accessKey} onChange={(e) => set({ ...v, accessKey: e.target.value })} required={req} />}</Field>
      <Field name="secretKey" label={`${pre}AWS secret access key`} error={errors?.secretKey}>{(p) => <input {...p} {...secret} value={v.secretKey} onChange={(e) => set({ ...v, secretKey: e.target.value })} required={req} />}</Field>
      <Field name="sessionToken" label="AWS session token" optional hint="Only for temporary keys (access key ID ASIA...)." error={errors?.sessionToken}>{(p) => <input {...p} {...secret} value={v.sessionToken} onChange={(e) => set({ ...v, sessionToken: e.target.value })} />}</Field>
    </div>
  );
  if (provider === "VertexAI") return (
    <Field name="googleKeyFile" label={`${pre}Google service-account key file`} error={errors?.googleKeyFile} hint={v.fileName ? `Selected: ${v.fileName}` : "A JSON file of type service_account, from Google Cloud IAM."}>
      {(p) => <input {...p} className={input} type="file" accept=".json,application/json" required={req && !v.googleKeyFile}
        onChange={async (e) => { const f = e.target.files?.[0]; e.target.value = ""; if (f) set({ ...v, googleKeyFile: await f.text(), fileName: f.name }); }} />}
    </Field>
  );
  return (
    <Field name="apiKey" label={`${pre}API key`} error={errors?.apiKey}>
      {(p) => <input {...p} {...secret} value={v.apiKey} onChange={(e) => set({ ...v, apiKey: e.target.value })} required={req} />}
    </Field>
  );
}

// Add a model (admins). A typed API key is stored only in Secret ambit-llm-<name>; the server never returns it.
// The name is a display name with any characters; the console makes the object name (and the Secret's name) from it.
export function AddModel({ onDone }: { onDone: () => void }) {
  const qc = useQueryClient();
  const config = useConfig().data;
  const gitops = config?.mode === "gitops";
  const namespace = config?.namespace ?? "ambit-system";
  const [operation] = useState(newOperation);
  const [displayName, setDisplayName] = useState("");
  const [provider, setProvider] = useState("OpenAI");
  const [modelID, setModelID] = useState("");
  const [baseURL, setBaseURL] = useState("");
  const [fmts, setFmts] = useState<string[]>([]);
  const [azure, setAzure] = useState({ resourceName: "", resourceType: "OpenAI", apiVersion: "", projectName: "" });
  const [region, setRegion] = useState("");
  const [projectId, setProjectId] = useState("");
  const [choice, setChoice] = useState<Credentials>("entered");
  const [keys, setKeys] = useState<KeyValues>(emptyKeys);
  const [secretName, setSecretName] = useState("");
  const [pr, setPR] = useState<PullRequest | null>(null);
  const cloud = cloudOnly(provider);
  const credentials: Credentials = choice;
  const secrets = useQuery({ queryKey: ["model-secrets"], enabled: credentials === "existing", queryFn: () => getJSON<string[]>("/api/model-secrets") });
  const models = useModels();
  const taken = useMemo(() => new Set(models.data?.map((m) => m.name)), [models.data]);
  const save = useMutation({
    mutationFn: () => {
      const body: Record<string, unknown> = { operation, displayName: displayName.trim(), provider, model: modelID.trim(), credentials };
      if (provider === "OpenAI" && baseURL.trim()) { body.baseURL = baseURL.trim(); if (fmts.length) body.formats = fmts; }
      if (provider === "Azure") {
        body.azure = { resourceName: azure.resourceName.trim(), resourceType: azure.resourceType,
          ...(azure.apiVersion && { apiVersion: azure.apiVersion }), ...(azure.resourceType === "Foundry" && { projectName: azure.projectName }) };
      }
      if (provider === "Bedrock" && region) body.bedrock = { region };
      if (provider === "VertexAI") body.vertexai = { projectId, ...(region && { region }) };
      if (credentials === "entered") Object.assign(body, keyBody(provider, keys));
      if (credentials === "existing") body.secretName = secretName;
      return sendJSON("POST", "/api/models", body);
    },
    onSuccess: (res) => {
      setKeys(emptyKeys); // the key leaves the page as soon as it is sent
      qc.invalidateQueries({ queryKey: ["models"] }); qc.invalidateQueries({ queryKey: ["model-secrets"] }); qc.invalidateQueries({ queryKey: ["unfinished-models"] });
      if (isProposed(res)) setPR(res.pullRequest); else onDone();
    },
  });
  const values = { displayName, provider, modelID, baseURL, azure, region, projectId, credentials, secretName, keys };
  const problems = modelProblems({ displayName, provider, modelID, baseURL, azure, projectId, credentials, secretName, keys });
  const f = useCreateForm({ problems, mutation: save, values, send: () => save.mutate(),
    fields: ["displayName", "name", "provider", "model", "baseURL", "azureResourceName", "azureProjectName", "projectId", "credentials", "secretName", "key", "apiKey", "accessKey", "secretKey", "sessionToken", "googleKeyFile"] });
  const e = f.errors;
  // The server's reason for the key (a key it cannot use) belongs under the key fields, whichever fields they are.
  const keyErrors = { ...e, ...(e.key && { [provider === "Bedrock" ? "accessKey" : provider === "VertexAI" ? "googleKeyFile" : "apiKey"]: e.key }) };
  if (pr) return <PullRequestNotice pr={pr} repository={config?.repository} onDone={onDone} />;
  const objectName = displayName.trim() ? savedAs(displayName, 63, "model", taken, operation) : "";
  return (
    <form className="mb-4 max-w-2xl space-y-3 rounded-md border border-line p-3" aria-label="Add model" {...f.form}>
      <div className="grid gap-3 sm:grid-cols-2">
        <NameField value={displayName} onChange={setDisplayName} error={e.displayName ?? e.name} placeholder="z-ai/glm-5.3"
          naming={{ max: 63, fallback: "model", taken, opSuffix: operation }} />
        <Field name="provider" label="Provider" error={e.provider}>
          {(p) => <select {...p} className={input} value={provider} onChange={(ev) => setProvider(ev.target.value)}>
            {Object.entries(providerName).map(([id, label]) => <option key={id} value={id}>{label}</option>)}
          </select>}
        </Field>
        <Field name="model" label="Model ID" hint="The name clients send in their requests." error={e.model}>
          {(p) => <input {...p} className={input} value={modelID} onChange={(ev) => setModelID(ev.target.value)} autoComplete="off" />}
        </Field>
        {provider === "OpenAI" && (
          <Field name="baseURL" label="Base URL" optional error={e.baseURL}
            hint="Only for a self-hosted, OpenAI-compatible server, with its API path, like http://vllm.models.svc:8000/v1.">
            {(p) => <input {...p} className={input} value={baseURL} onChange={(ev) => setBaseURL(ev.target.value)} placeholder="optional" autoComplete="off" />}
          </Field>
        )}
      </div>
      {provider === "OpenAI" && baseURL.trim() !== "" && (
        <fieldset className="text-small"><legend className="mb-1 text-muted">Formats the server implements (optional)</legend>
          <div className="flex flex-wrap gap-x-4 gap-y-1">
            {formats.map((fm) => (
              <label key={fm} className="flex items-center gap-2">
                <input type="checkbox" checked={fmts.includes(fm)} onChange={(ev) => setFmts(ev.target.checked ? [...fmts, fm] : fmts.filter((x) => x !== fm))} /> {fm}
              </label>
            ))}
          </div>
        </fieldset>
      )}
      {provider === "Azure" && (
        <div className="grid gap-3 sm:grid-cols-2">
          <Field name="azureResourceName" label="Azure resource name" error={e.azureResourceName}>{(p) => <input {...p} className={input} value={azure.resourceName} onChange={(ev) => setAzure({ ...azure, resourceName: ev.target.value })} />}</Field>
          <Field name="azureResourceType" label="Azure resource type">
            {(p) => <select {...p} className={input} value={azure.resourceType} onChange={(ev) => setAzure({ ...azure, resourceType: ev.target.value })}>
              <option value="OpenAI">OpenAI</option><option value="Foundry">Foundry</option>
            </select>}
          </Field>
          <Field name="azureApiVersion" label="API version" optional>{(p) => <input {...p} className={input} value={azure.apiVersion} onChange={(ev) => setAzure({ ...azure, apiVersion: ev.target.value })} placeholder="v1" />}</Field>
          {azure.resourceType === "Foundry" && <Field name="azureProjectName" label="Foundry project name" error={e.azureProjectName}>{(p) => <input {...p} className={input} value={azure.projectName} onChange={(ev) => setAzure({ ...azure, projectName: ev.target.value })} />}</Field>}
        </div>
      )}
      {provider === "Bedrock" && <Field name="region" label="AWS region" optional hint="Default us-east-1.">{(p) => <input {...p} className={input} value={region} onChange={(ev) => setRegion(ev.target.value)} placeholder="eu-west-1" />}</Field>}
      {provider === "VertexAI" && (
        <div className="grid gap-3 sm:grid-cols-2">
          <Field name="projectId" label="Google Cloud project ID" error={e.projectId}>{(p) => <input {...p} className={input} value={projectId} onChange={(ev) => setProjectId(ev.target.value)} />}</Field>
          <Field name="region" label="Region" optional hint="Default global.">{(p) => <input {...p} className={input} value={region} onChange={(ev) => setRegion(ev.target.value)} placeholder="europe-west4" />}</Field>
        </div>
      )}

      <fieldset className="space-y-2">
        <legend className="mb-1 font-medium">How the provider key is given</legend>
        <label className="flex items-center gap-2"><input type="radio" name="credentials" checked={credentials === "entered"} onChange={() => setChoice("entered")} /> {enterLabel(provider)}</label>
        {credentials === "entered" && (
          <div className="ml-6 space-y-2">
            <KeyFields provider={provider} v={keys} set={setKeys} errors={keyErrors} />
            <div className="space-y-1 rounded-md border border-line-soft bg-bg p-2 text-small text-muted" data-testid="key-caveat">
              <p>The key is stored in the Kubernetes Secret <span className="font-mono">ambit-llm-{objectName || "<name>"}</span> in the namespace <span className="font-mono">{namespace}</span>. Anyone who can read Secrets in this namespace can read the key. The console never shows the key again. For production, create the Secret with your secret manager (for example External Secrets) and choose <strong>Use an existing Secret</strong>.</p>
              {gitops && <p>The key is not put in Git. The console writes the Secret to the cluster now; the pull request adds only the Model. If you rebuild the cluster from Git, create the Secret again.</p>}
            </div>
          </div>
        )}
        <label className="flex items-center gap-2"><input type="radio" name="credentials" checked={credentials === "existing"} onChange={() => setChoice("existing")} /> Use an existing Secret</label>
        {credentials === "existing" && (
          <div className="ml-6 space-y-2">
            <Field name="secretName" label="Secret" error={e.secretName}>
              {(p) => <select {...p} className={input} value={secretName} onChange={(ev) => setSecretName(ev.target.value)}>
                <option value="">Choose a Secret</option>
                {secrets.data?.map((n) => <option key={n} value={n}>{n}</option>)}
              </select>}
            </Field>
            {secrets.isError && <p className="text-small text-bad" role="alert">{secrets.error.message}</p>}
            {secrets.data?.length === 0 && <p className="text-small text-muted">No Secret named <span className="font-mono">ambit-llm-*</span> yet.</p>}
            <p className="text-small text-muted">Create one with: <code className="font-mono">kubectl -n {namespace} create secret generic ambit-llm-{"<name>"} --from-literal=Authorization=&lt;api key&gt;</code>{cloud && " (Bedrock keys: accessKey and secretKey; Vertex AI: credentials.json — see the provider docs)"}</p>
          </div>
        )}
        {cloud && (
          <label className="flex items-center gap-2"><input type="radio" name="credentials" checked={credentials === "cloud"} onChange={() => setChoice("cloud")} /> Use the gateway's cloud identity</label>
        )}
        {e.credentials && <p className="text-small text-bad" role="alert">{e.credentials}</p>}
      </fieldset>

      <SubmitBar label="Create model" verb="create the model" pending={save.isPending} problems={f.problems} formError={f.formError} onCancel={onDone} />
    </form>
  );
}

// Keys the console stored for a model that was never added (the pull request was closed, or a step failed), or whose
// model was deleted while the key stayed (GitOps mode, or a failed removal).
export function UnfinishedModels() {
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["unfinished-models"], queryFn: () => getJSON<Unfinished[]>("/api/models/unfinished") });
  const remove = useMutation({
    mutationFn: (secret: string) => sendJSON("DELETE", `/api/models/unfinished/${encodeURIComponent(secret)}`),
    onSuccess: () => { qc.invalidateQueries({ queryKey: ["unfinished-models"] }); qc.invalidateQueries({ queryKey: ["model-secrets"] }); },
  });
  if (!q.data?.length) return null;
  return (
    <div className="mb-4 max-w-2xl rounded-md border border-line p-3" data-testid="unfinished-models">
      <p className="font-medium">Keys without a model</p>
      <p className="mb-2 text-small text-muted">The console stored these keys, but their model was not added or was deleted.</p>
      <ul className="space-y-1">
        {q.data.map((u) => (
          <li key={u.secret} className="flex flex-wrap items-center gap-2 text-small">
            <span className="font-mono">{u.model}</span>{u.deleted && <span className="text-muted">(deleted)</span>}<span className="text-muted">key in <span className="font-mono">{u.secret}</span></span>
            <Button variant="outline" className="w-auto" disabled={remove.isPending} onClick={() => remove.mutate(u.secret)}>Remove key</Button>
          </li>
        ))}
      </ul>
      {remove.isError && <p className="text-small text-bad" role="alert">{remove.error.message}</p>}
    </div>
  );
}
