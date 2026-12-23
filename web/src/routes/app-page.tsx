// The App page (/settings/apps/<name>, admins only, issue 489): one app, what was set up at the provider and in Ambit, the
// servers that use it and the people who connected it. Its actions are those of the Apps table.
import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useNavigate, useParams } from "@tanstack/react-router";
import { ApiError, getJSON, isProposed, sendJSON, useConfig, useMe, type AppPageData, type PresetView, type PullRequest } from "@/api";
import { Button } from "@/components/ui/button";
import { Crumbs, DangerZone, DetailHeader, DetailPage, DetailSkeleton, Empty, ErrorWithRetry, Facts, linkClass, Section, TitleHeading } from "@/components/detail";
import { PersonLink } from "@/components/person-link";
import { PullRequestNotice } from "@/components/pull-request";
import { Shell, Status } from "@/components/shell";
import { CopyLine, SetupSteps } from "@/routes/app-preset";
import { Revokes, UnfinishedAdditions } from "@/routes/apps";
import { day } from "@/routes/keys";

const th = "py-1.5 pr-3 text-left font-mono text-label font-medium uppercase tracking-[.1em] text-muted";
const td = "py-1.5 pr-3 align-top [overflow-wrap:anywhere]";

function Body({ a }: { a: AppPageData }) {
  const qc = useQueryClient();
  const navigate = useNavigate();
  const config = useConfig().data;
  const gitops = config?.mode === "gitops";
  const presets = useQuery({ queryKey: ["presets"], enabled: !!a.preset, queryFn: () => getJSON<PresetView[]>("/api/presets") });
  // "crm@3", or "custom from crm@3" when the values were changed.
  const presetID = a.preset?.replace("custom from ", "").split("@")[0];
  const preset = presets.data?.find((p) => p.id === presetID);
  const [confirm, setConfirm] = useState(false);
  const [pr, setPR] = useState<PullRequest | null>(null);
  const changed = () => { for (const key of ["app", "apps", "connections"]) qc.invalidateQueries({ queryKey: [key] }); };
  const path = `/api/apps/${encodeURIComponent(a.name)}`;
  const bind = useMutation({ mutationFn: () => sendJSON("PUT", `${path}/bind`, {}), onSuccess: (res) => { changed(); if (isProposed(res)) setPR(res.pullRequest); } });
  const remove = useMutation({
    mutationFn: () => sendJSON("DELETE", path),
    onSuccess: (res) => { setConfirm(false); qc.invalidateQueries({ queryKey: ["apps"] }); if (isProposed(res)) setPR(res.pullRequest); else navigate({ to: "/settings/apps" }); },
  });
  return (
    <>
      <DetailHeader title={a.displayName} name={a.name} status={<Status ready={a.ready} text={a.ready === "Unknown" ? "Added" : undefined} />}
        actions={!a.bound && a.bindTo ? <Button className="w-auto" disabled={bind.isPending} onClick={() => bind.mutate()}>Bind to its server</Button> : undefined} />
      {a.message && <p className="mb-3 text-muted">{a.message}</p>}
      {!a.bound && a.bindTo && <p className="mb-3 text-small">Not bound to a server. It can be bound to <span className="break-all font-mono">{a.bindTo}</span>.
        {gitops && " After the change is merged, people who already connected this app must connect it again once."}</p>}
      {bind.isError && <p className="mb-3 text-bad" role="alert">{bind.error.message}</p>}
      {pr && <PullRequestNotice pr={pr} repository={config?.repository} onDone={() => setPR(null)} />}
      <UnfinishedAdditions only={a.name} />
      <Section id="provider" title="At the provider" query={a.preset ? presets : undefined}>
        {preset && <SetupSteps setup={preset.setup} />}
        <p className="my-2">The OAuth app at the provider needs this callback URL:</p>
        <CopyLine text={a.callbackURL} />
      </Section>
      <Section id="ambit" title="In Ambit">
        <Facts items={[
          ["Client ID", <span className="font-mono">{a.clientID}</span>],
          ["Client secret", <span data-testid="app-secret">{a.clientSecretSet ? "The app refers to a Secret for it. It is never shown." : "Not set"}</span>],
          ["Scopes", a.scopes.length ? <span className="font-mono">{a.scopes.join(" ")}</span> : "none"],
          ["Authorization URL", <span className="font-mono text-small">{a.authorizationURL}</span>],
          ["Token URL", <span className="font-mono text-small">{a.tokenURL}</span>],
          ["Revocation URL", a.revocationURL ? <span className="font-mono text-small">{a.revocationURL}</span> : "none"],
          ["Revokes on offboarding", <Revokes url={a.revocationURL} />],
          ["Preset version", <span data-testid="app-preset">{a.preset ?? "none: the details were typed in"}
            {a.newerPreset && <span className="block text-small text-warn">A newer preset exists (version {a.newerPreset.version}): {a.newerPreset.changes.join("; ")}</span>}</span>],
          ["Added by", a.gitManaged ? "Git" : a.createdBy ? <PersonLink email={a.createdBy} /> : "not recorded"],
        ]} />
      </Section>
      <Section id="servers" title="Servers that use it">
        {a.servers.length === 0 ? <Empty>No server uses this app. Add or request a server that signs in with it.</Empty>
          : <ul>{a.servers.map((s) => <li key={s.name}><Link to="/servers/$name" params={{ name: s.name }} className={linkClass}>{s.displayName || s.name}</Link></li>)}</ul>}
      </Section>
      <Section id="people" title="People who connected it">
        {a.people.length === 0 ? <Empty>Nobody has connected this app. People connect it under My connections.</Empty> : (
          <div className="overflow-x-auto" tabIndex={0} role="region" aria-label="People who connected it">
            <table className="w-full border-collapse text-body">
              <thead><tr className="border-b border-line"><th className={th}>Person</th><th className={th}>Connected</th><th className={th}>State</th></tr></thead>
              <tbody className="[&>tr]:border-b [&>tr]:border-line-soft">
                {a.people.map((p) => (
                  <tr key={p.email}><td className={td}><PersonLink email={p.email} person={p.person} /></td><td className={td}>{day(p.connectedAt)}</td>
                    <td className={td}>{p.state === "broken" ? "Needs a new connection" : p.state}</td></tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
        <p className="mt-2 text-small text-muted">Earlier holders of an address and erased people are not listed.</p>
      </Section>
      <DangerZone>
        {a.gitManaged && !gitops ? <p className="text-muted">This app is managed in Git: remove it there.</p>
          : confirm ? (
            <div className="flex flex-wrap items-center gap-2" role="alert">
              <span>Users can no longer use {a.displayName}.</span>
              <Button className="w-auto" disabled={remove.isPending} onClick={() => remove.mutate()}>Remove app</Button>
              <Button variant="outline" className="w-auto" onClick={() => setConfirm(false)}>Keep it</Button>
            </div>
          ) : <Button variant="outline" className="w-auto" onClick={() => setConfirm(true)}>Remove {a.name}</Button>}
        {remove.isError && <p className="mt-2 text-bad" role="alert">{remove.error.message}</p>}
      </DangerZone>
    </>
  );
}

export function AppPage() {
  const { name } = useParams({ strict: false }) as { name: string };
  const role = useMe().data?.role;
  const q = useQuery({ queryKey: ["app", name], enabled: role === "admin", retry: false, queryFn: () => getJSON<AppPageData>(`/api/apps/${encodeURIComponent(name)}/page`) });
  const missing = q.error instanceof ApiError && q.error.status === 404;
  return (
    <Shell crumb={<Crumbs items={[{ label: "Settings" }, { label: "Apps", to: "/settings/apps" }, { label: name }]} />}>
      <DetailPage nav={q.data ? [["provider", "Provider"], ["ambit", "In Ambit"], ["servers", "Servers"], ["people", "People"]] : []} ready={!!q.data}>
        {role && role !== "admin" ? <><TitleHeading>App</TitleHeading><p role="alert">Only admins can see this page.</p></>
          : q.data && !missing ? <Body a={q.data} />
          : missing ? <><TitleHeading>{name}</TitleHeading><p role="alert">There is no app named {name}. It may have been removed.</p>
              <Link to="/settings/apps" className={linkClass}>Back to Apps</Link></>
          : q.isError ? <><TitleHeading>{name}</TitleHeading><ErrorWithRetry error={q.error} onRetry={() => q.refetch()} /></>
          : <DetailSkeleton />}
      </DetailPage>
    </Shell>
  );
}
