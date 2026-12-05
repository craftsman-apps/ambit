import { useEffect, useRef, useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { sendJSON } from "@/api";
import { Button } from "@/components/ui/button";
import { Shell } from "@/components/shell";
import { field, scopeName } from "@/routes/keys";

// What the command asked for. The console never shows the code or the device secret again.
type CLIRequest = { id: string; name: string; scope: keyof typeof scopeName; days: number; machine: string; asked: string; from?: string; fromShared?: boolean };

// Sign-in of `ambit key create`: the person types the code that the command printed, sees what the command asks for,
// and confirms or denies. The command then makes the key itself; nothing about the key is shown here.
export function CLIPage() {
  const [code, setCode] = useState("");
  const [request, setRequest] = useState<CLIRequest | null>(null);
  const [done, setDone] = useState<"confirmed" | "denied" | null>(null);
  const result = useRef<HTMLDivElement>(null);
  const panel = useRef<HTMLDivElement>(null);
  // After each step, keyboard and screen reader users are taken to the new content.
  useEffect(() => { if (request) panel.current?.focus(); }, [request]);
  useEffect(() => { if (done) result.current?.focus(); }, [done]);
  const lookup = useMutation({
    gcTime: 0,
    mutationFn: () => sendJSON("POST", "/api/cli/lookup", { code: code.trim() }) as Promise<CLIRequest>,
    onSuccess: (r) => setRequest(r),
  });
  const decide = useMutation({
    gcTime: 0,
    mutationFn: (approve: boolean) => sendJSON("POST", `/api/cli/requests/${encodeURIComponent(request!.id)}/${approve ? "confirm" : "deny"}`, {}).then(() => approve),
    onSuccess: (approve) => { setDone(approve ? "confirmed" : "denied"); setRequest(null); setCode(""); },
  });
  return (
    <Shell crumb="You / Sign in a command">
      <section className="max-w-2xl space-y-4 p-5">
        <div>
          <h1 className="text-h1 font-semibold tracking-tight">Sign in a command</h1>
          <p className="text-muted">The <span className="font-mono">ambit key create</span> command asks you to confirm here, because it cannot sign in to the console by itself. Type the code that the command printed in your terminal.</p>
        </div>
        <div ref={result} tabIndex={-1} className="outline-none" role="status" aria-live="polite">
          {done === "confirmed" && <p className="rounded-md border border-ok p-3" data-testid="cli-confirmed">Confirmed. Go back to your terminal: the command continues by itself and creates the key there. The console does not show the key.</p>}
          {done === "denied" && <p className="rounded-md border border-line p-3" data-testid="cli-denied">Denied. The command stops, and no key is created.</p>}
        </div>
        {!request && !done && (
          <form className="space-y-3 rounded-md border border-line p-4" aria-label="Enter the code" onSubmit={(e) => { e.preventDefault(); lookup.mutate(); }}>
            <label className="block"><span className="mb-1 block text-muted">Code</span>
              <input className={`${field} font-mono uppercase tracking-widest`} value={code} onChange={(e) => setCode(e.target.value)} maxLength={16}
                placeholder="ABCD-2345" autoComplete="off" autoCapitalize="characters" spellCheck={false} autoFocus required aria-describedby="cli-code-help" /></label>
            <p id="cli-code-help" className="text-small text-muted">Letters and digits only. A dash or a space does not matter.</p>
            {lookup.isError && <p className="text-bad" role="alert">{lookup.error.message}</p>}
            <Button type="submit" className="w-auto" disabled={lookup.isPending || !code.trim()}>Continue</Button>
          </form>
        )}
        {request && (
          <div ref={panel} tabIndex={-1} className="space-y-3 rounded-md border border-line p-4 outline-none" role="group" aria-labelledby="cli-request-title">
            <h2 id="cli-request-title" className="font-semibold">A command asks to create a key for you</h2>
            <dl className="grid grid-cols-[max-content_1fr] gap-x-4 gap-y-1">
              <dt className="text-muted">Key name</dt><dd><span data-testid="cli-name">{request.name}</span> <span className="text-small text-muted">(sent by the command)</span></dd>
              <dt className="text-muted">Opens</dt><dd>{scopeName[request.scope]}</dd>
              <dt className="text-muted">Valid for</dt><dd>{request.days} days</dd>
              <dt className="text-muted">Computer</dt><dd data-testid="cli-machine"><span className="font-mono">{request.machine}</span> <span className="text-small text-muted">(the command sends this name itself; Ambit cannot check it)</span></dd>
              {request.from && <><dt className="text-muted">Asked from</dt><dd data-testid="cli-from"><span className="font-mono">{request.from}</span> <span className="text-small text-muted">{request.fromShared
                ? "(an address inside a private or shared network. A node or a load balancer often puts its own address in place of the caller's, so this address can be the same for every request: it does not show who started the command)"
                : "(the address that the Gateway saw the command connect from: the address of a network, not of the computer)"}</span></dd></>}
              <dt className="text-muted">Asked at</dt><dd><time dateTime={request.asked}>{new Date(request.asked).toLocaleString()}</time></dd>
            </dl>
            <p>If you confirm, the command creates this one key for you and stores it on that computer. The key acts as you. <strong>Confirm only if you started the command yourself, just now.</strong> If you did not, choose Deny.</p>
            {decide.isError && <p className="text-bad" role="alert">{decide.error.message}</p>}
            <div className="flex gap-2">
              <Button type="button" className="w-auto" disabled={decide.isPending} onClick={() => decide.mutate(true)}>Confirm: create the key</Button>
              <Button type="button" variant="outline" className="w-auto" disabled={decide.isPending} onClick={() => decide.mutate(false)}>Deny</Button>
            </div>
          </div>
        )}
      </section>
    </Shell>
  );
}
