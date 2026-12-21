import { Navigate } from "@tanstack/react-router";
import { useLoginOptions, useMe } from "@/api";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Wordmark } from "@/components/wordmark";
import { ThemeSwitch } from "@/components/theme-switch";

// The sentence FX8a shows for a sign-in that arrived with another account (console AddressReusedText); the callback
// sends the browser here with the reason so the sentence is on the login page, in the same plain layout, light and dark.
const REFUSED_TEXT = "Sign-in refused: this email address belonged to another account before. An admin of Ambit must confirm that it now belongs to you.";

function RefusalPage() {
  return (
    <main className="flex min-h-screen flex-col items-center justify-center px-4">
      <Card className="w-full max-w-sm" data-testid="sign-in-refused">
        <Wordmark />
        <h1 className="mt-6 text-lg font-semibold">Sign-in refused</h1>
        <p className="mt-3 text-body" role="alert">{REFUSED_TEXT}</p>
        <p className="mt-3 text-body text-muted">An admin decides in Settings → Offboarding. Then sign in again.</p>
        <Button asChild variant="outline" className="mt-5">
          <a href="/login">Back to sign in</a>
        </Button>
      </Card>
      <div className="mt-4"><ThemeSwitch /></div>
    </main>
  );
}

export function LoginPage() {
  const refused = new URLSearchParams(window.location.search).get("error");
  if (refused === "address-reused" || refused === "address-held") return <RefusalPage />;
  return <SignInPage />;
}

function SignInPage() {
  const me = useMe();
  const opts = useLoginOptions();
  if (me.data) return <Navigate to="/" />;
  const sso = opts.data?.sso ?? [];
  return (
    <main className="flex min-h-screen flex-col items-center justify-center px-4">
      <Card className="w-full max-w-sm">
        <Wordmark />
        <h1 className="mt-6 text-lg font-semibold">Sign in</h1>
        <p className="mb-5 text-body text-muted">
          {opts.data?.bootstrap ? "Use your company account, or the bootstrap admin during first setup." : "Use your company account."}
        </p>
        {opts.isError && <p className="mb-4 text-body text-warn">Could not load sign-in options. Reload the page.</p>}
        <div className="space-y-2">
          {sso.map((c) => (
            <Button key={c.id} asChild variant={opts.data?.bootstrap ? "outline" : "primary"}>
              <a href={`/auth/login?connector=${encodeURIComponent(c.id)}`}>Continue with {c.name}</a>
            </Button>
          ))}
          {opts.data && sso.length === 0 && (
            <Button variant="placeholder" disabled>
              Company SSO is not connected yet
            </Button>
          )}
        </div>
        {opts.data?.bootstrap && (
          <>
            <div className="my-4 flex items-center gap-3 font-mono text-small uppercase tracking-widest text-muted before:h-px before:flex-1 before:bg-line after:h-px after:flex-1 after:bg-line">
              bootstrap admin
            </div>
            <Button asChild variant={sso.length ? "outline" : "primary"}>
              <a href="/auth/login?connector=local">Sign in with bootstrap admin</a>
            </Button>
            <p className="mt-4 text-small text-warn">
              The bootstrap admin is for first setup only. Turn it off after you connect SSO.
            </p>
            <p className="mt-2 text-small text-muted" data-testid="lost-password-hint">
              Lost the password? Run <code>ambit admin reset-password</code> (on a cluster made by <code>ambit local up</code>:
              {" "}<code>ambit local password</code>). It makes a new one. Ambit keeps only a hash of the password, in the Secret{" "}
              <code>ambit-initial-admin</code>
              {opts.data.namespace && <> in the namespace <code>{opts.data.namespace}</code></>}, so it cannot show the old one.
            </p>
          </>
        )}
      </Card>
      <div className="mt-4"><ThemeSwitch /></div>
    </main>
  );
}
