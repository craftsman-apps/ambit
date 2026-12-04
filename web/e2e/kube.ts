import { execFileSync, type ExecFileSyncOptions, type ExecFileSyncOptionsWithStringEncoding } from "node:child_process";

// Every kubectl call in the e2e tests goes through here. Without --context, kubectl uses whatever cluster is
// current, and without any kubeconfig it uses localhost:8080, which can be a real Ambit install on a developer
// machine. So the test cluster must be named: AMBIT_E2E_CONTEXT (set by `make test-ui`), and optionally
// AMBIT_E2E_KUBECONFIG. Nothing runs, and kubectl is not started, when the context is missing.
export function kubeContext(env: NodeJS.ProcessEnv = process.env): string {
  return (env.AMBIT_E2E_CONTEXT ?? "").trim();
}

// The kubectl arguments that name the cluster; throws when no test context is set.
export function kubeTarget(env: NodeJS.ProcessEnv = process.env): string[] {
  const context = kubeContext(env);
  if (!context) {
    throw new Error("AMBIT_E2E_CONTEXT is not set: the e2e tests will not run kubectl without an explicit test context (for example kind-ambit). Use `make test-ui`.");
  }
  const kubeconfig = (env.AMBIT_E2E_KUBECONFIG ?? "").trim();
  return [...(kubeconfig ? ["--kubeconfig", kubeconfig] : []), "--context", context];
}

export function kubectl(args: string[], options: ExecFileSyncOptionsWithStringEncoding): string;
export function kubectl(args: string[], options?: ExecFileSyncOptions): Buffer;
export function kubectl(args: string[], options: ExecFileSyncOptions = {}) {
  return execFileSync("kubectl", [...kubeTarget(), ...args], options);
}
