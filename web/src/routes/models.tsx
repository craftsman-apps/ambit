import { useState } from "react";
import { Link } from "@tanstack/react-router";
import { useConfig, useMe, useModels } from "@/api";
import { Button } from "@/components/ui/button";
import { useQuickLook } from "@/components/detail";
import { Shell, Status } from "@/components/shell";
import { SideLayout } from "@/components/side-layout";
import { closedWording } from "@/lib/audit-mode";
import { degradedReason } from "@/lib/model-detail";
import { providerName } from "@/lib/providers";
import { AddModel, UnfinishedModels } from "@/routes/add-model";
import { ModelQuickLook, priceText, refusedText } from "@/routes/model-detail";

const th = "px-3 py-2.5 font-medium";
const pageOf = (name: string) => `/models/${encodeURIComponent(name)}`;

// The list: read-only columns. A row click opens the quick look (?model=), the name opens the page, Test opens the
// page at its test section. Edit price, Change key and Delete are on the page.
export function ModelsPage() {
  const q = useModels();
  const admin = useMe().data?.role === "admin";
  const audit = useConfig().data?.accessMode === "audit";
  const [adding, setAdding] = useState(false);
  const ql = useQuickLook("model", (q.data ?? []).map((m) => m.name), pageOf);
  return (
    <Shell crumb="Govern / Models">
      <SideLayout kind="models" label={`Quick look: ${ql.selected ?? ""}`} open={ql.selected !== undefined} onClose={ql.close} phone="hidden"
        side={ql.selected !== undefined ? <ModelQuickLook name={ql.selected} onClose={ql.close} /> : null}>
        <section className="min-w-0 p-5">
          <h1 className="text-h1 font-semibold tracking-tight">Models</h1>
          <p className="mb-4 text-muted">{closedWording(audit, admin).models}</p>
          {admin && !adding && <Button className="mb-4 w-auto" onClick={() => setAdding(true)}>Add model</Button>}
          {admin && adding && <AddModel onDone={() => setAdding(false)} />}
          {admin && <UnfinishedModels />}
          {q.isError && <p className="text-bad">{q.error.message}</p>}
          <div className="relative overflow-x-auto"><table className="w-full border-collapse"> {/* relative: the sr-only header cell is absolute and must be clipped by this box */}
            <thead>
              <tr className="border-b border-line text-left font-mono text-label uppercase tracking-[.1em] text-muted">
                <th className={th}>Model</th><th className={th}>Name clients send</th>
                <th className={th}>Provider</th><th className={th}>{admin ? "Who can use it" : "Open to you through"}</th>
                <th className={th}>Price</th><th className={th}>Status</th>
                {admin && <th className={th}>Key</th>}
                <th className={th}><span className="sr-only">Actions</span></th>
              </tr>
            </thead>
            <tbody>
              {q.data?.map((m) => (
                <tr key={m.name} {...ql.rowProps(m.name)} className={ql.rowClass(m.name)} data-testid={`model-${m.name}`}>
                  <td className="px-3 py-2.5"><Link to={pageOf(m.name)} className="text-accent-text underline">{m.displayName || m.name}</Link>{m.displayName && m.displayName !== m.name && <span className="block font-mono text-small text-muted">{m.name}</span>}</td>
                  <td className="px-3 py-2.5 font-mono text-small">{m.model}</td>
                  <td className="px-3 py-2.5">{providerName[m.provider] ?? m.provider}</td>
                  <td className="px-3 py-2.5">{m.allSignedIn ? "Everyone signed in" : m.allowedGroups.length || m.allowedUsers.length ? <>
                    {m.allowedGroups.join(", ")}
                    {m.allowedUsers.length > 0 && <span className="block font-mono text-small">{m.allowedUsers.join(", ")}</span>}</> : <span className="text-muted">{admin ? "Nobody yet" : closedWording(audit, false).noServerRule}</span>}</td>
                  <td className="px-3 py-2.5">
                    {m.price ? <span className="font-mono text-small">{priceText(m.price)}</span> : <span className="text-muted">No price</span>}
                    {refusedText(m.message) && <span className="block text-small text-warn">{refusedText(m.message)}</span>}
                  </td>
                  <td className="px-3 py-2.5"><Status ready={m.ready} />{degradedReason(m) && <span className="block text-small text-bad">{degradedReason(m)}</span>}</td>
                  {admin && (
                    <td className="px-3 py-2.5 text-small text-muted">{m.consoleKey ? "Set in the console" : m.keySecret ? "Managed outside the console" : "Cloud identity"}</td>
                  )}
                  <td className="px-3 py-2.5"><Link to={pageOf(m.name)} hash="test" className="text-accent-text underline" aria-label={`Test ${m.name}`}>Test</Link></td>
                </tr>
              ))}
            </tbody>
          </table></div>
          <p className="mt-3 text-small text-muted">Price suggestions come from LiteLLM's model price list (<a className="underline" href="/api/prices/licence">LiteLLM licence</a>).</p>
        </section>
      </SideLayout>
    </Shell>
  );
}
