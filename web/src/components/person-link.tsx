import type { ReactNode } from "react";
import { Link } from "@tanstack/react-router";
import { linkClass } from "@/components/detail";
import { useIsAdmin } from "@/lib/overview-data";

// A person's address, linked to their page for an admin. Anyone else gets plain text and no sign of the page. A value that is
// not a person's address (a group, a service account, a person ID) is never linked.
export const isPersonAddress = (v: string) => v.includes("@") && !v.startsWith("group:") && !v.endsWith("@svc.ambit.internal");

export function PersonLink({ email, children }: { email: string; children?: ReactNode }) {
  const admin = useIsAdmin();
  const text = children ?? email;
  return admin && isPersonAddress(email) ? <Link to="/people/$email" params={{ email }} className={linkClass}>{text}</Link> : <>{text}</>;
}
