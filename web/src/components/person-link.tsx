// The way to a person page, for admins only. The page's address holds the person ID, never the email address. Where only the
// address is known, it goes to the console in the body of a request, which answers with the ID.
import { useState, type ReactNode } from "react";
import { useMutation } from "@tanstack/react-query";
import { Link, useNavigate } from "@tanstack/react-router";
import { sendJSON } from "@/api";
import { Button } from "@/components/ui/button";
import { linkClass } from "@/components/detail";
import { inputClass } from "@/components/form";
import { useIsAdmin } from "@/lib/overview-data";

// A value that is not a person's address (a group, a service account, a person ID) is never linked.
export const isPersonAddress = (v: string) => v.includes("@") && !v.startsWith("group:") && !v.endsWith("@svc.ambit.internal");

function useOpenPerson() {
  const navigate = useNavigate();
  return useMutation({
    mutationFn: (email: string) => sendJSON("POST", "/api/people/lookup", { email }) as Promise<{ person: string }>,
    onSuccess: ({ person }) => navigate({ to: "/people/$id", params: { id: person } }),
  });
}

function LookupButton({ email, children }: { email: string; children: ReactNode }) {
  const open = useOpenPerson();
  return (
    <>
      {/* A table row around it may open something else: the click stops here. */}
      <button type="button" className={`${linkClass} text-left [overflow-wrap:anywhere]`} disabled={open.isPending}
        onClick={(e) => { e.stopPropagation(); open.mutate(email); }}>{children}</button>
      {open.isError && <span role="alert" className="block font-sans text-small text-bad">{open.error.message}</span>}
    </>
  );
}

// person is the ID, when the answer that holds the address has it.
export function PersonLink({ email, person, children }: { email: string; person?: string; children?: ReactNode }) {
  const admin = useIsAdmin();
  const text = children ?? email;
  if (!admin) return <>{text}</>;
  if (person) return <Link to="/people/$id" params={{ id: person }} className={linkClass} onClick={(e) => e.stopPropagation()}>{text}</Link>;
  return isPersonAddress(email) ? <LookupButton email={email}>{text}</LookupButton> : <>{text}</>;
}

// For an admin who knows only the address. No list of people.
export function FindPerson() {
  const admin = useIsAdmin();
  const open = useOpenPerson();
  const [email, setEmail] = useState("");
  const submit = (e: { preventDefault(): void }) => { e.preventDefault(); if (email.trim()) open.mutate(email.trim()); };
  return admin && (
    <form onSubmit={submit} className="space-y-2 rounded-md border border-line p-4">
      <label htmlFor="find-person" className="block font-semibold">Open the page of a person</label>
      <div className="flex flex-wrap gap-2">
        <input id="find-person" type="text" inputMode="email" autoComplete="off" className={`${inputClass} max-w-sm`} placeholder="Email address" value={email} onChange={(e) => setEmail(e.target.value)} />
        <Button type="submit" variant="outline" className="w-auto" disabled={open.isPending || !email.trim()}>Open</Button>
      </div>
      {open.isError && <p role="alert" className="text-bad">{open.error.message}</p>}
    </form>
  );
}
