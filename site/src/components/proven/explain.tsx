import type {ReactNode} from 'react';
import {Term} from '../terms/Term.ts';

// What each check of an Ambit Proven report is, what it proves and what it does not, in plain words, by check id. The numbers of a
// result are not here: the overview reads them from the report (ProvenOverview.tsx). Where a card explains a word itself (the
// name of a check), the word has no term note at that place. A check that has no entry here shows the summary of the report instead.
export type Explain = {tool: ReactNode; is: ReactNode; proves: ReactNode; not: ReactNode; run?: ReactNode};

export const EXPLAIN: Record<string, Explain> = {
  scorecard: {
    tool: <><a href="https://scorecard.dev/">OpenSSF Scorecard</a></>,
    is: 'An automated check by the OpenSSF. It reads the project\'s GitHub repository and gives about 18 sub-scores from 0 to 10, for example: are changes reviewed before they are merged, are dependencies pinned, are releases signed. It adds them up to one weighted score.',
    proves: 'How the project is built and maintained, measured with the same public rules that are used for many thousands of open-source projects.',
    not: 'Anything about what the software does when it runs. Some sub-scores depend on the size of the team: for example, Code-Review needs a second person to approve each change.',
    run: <a href="https://scorecard.dev/viewer/?uri=github.com/craftsman-apps/ambit">Ambit's live result on scorecard.dev</a>,
  },
  bestpractices: {
    tool: <a href="https://www.bestpractices.dev/">bestpractices.dev</a>,
    is: 'A public list of good practices for open-source projects, kept by the OpenSSF. For example: the project has a security policy, has automated tests, and fixes known vulnerabilities in time. The project answers each item with a link to evidence, and anyone can read the answers.',
    proves: 'That the project follows known good practices, with evidence that a reader can check.',
    not: 'The answers are given by the project itself. The badge does not test the code.',
  },
  slsa: {
    tool: <>GitHub artifact attestations, which follow the <a href="https://slsa.dev/">SLSA standard</a></>,
    is: <>SLSA (say "salsa") is a public standard for how software is built. At Build level 3, the build service itself writes a signed record of each file, its <Term id="provenance">provenance</Term>: what was built, from which source code, and by which workflow. The build steps cannot change that record.</>,
    proves: <>Each file of the release, the console image and both <Term id="helm-chart">Helm charts</Term> were built by Ambit's release workflow from the tagged source code. A file that was changed after the build no longer matches its record.</>,
    not: 'That the source code is free of bugs or vulnerabilities. It proves where a file came from, not that it is safe.',
    run: <>Check it yourself: <code>gh attestation verify ambit_linux_amd64.tar.gz --repo craftsman-apps/ambit</code></>,
  },
  sigstore: {
    tool: <><a href="https://www.sigstore.dev/">Sigstore</a> and its tool <Term id="cosign">cosign</Term></>,
    is: 'Sigstore is a free public signing service from the OpenSSF. The release workflow signs each file with a short-lived certificate that names the workflow, so there is no long-lived private key that someone could steal. Every signature is written to a public log that anyone can search.',
    proves: <>The file or <Term id="container-image">image</Term> you downloaded is the one that Ambit's release workflow signed, and nobody changed it after.</>,
    not: 'That the content is free of vulnerabilities.',
  },
  sbom: {
    tool: <>Format: <a href="https://spdx.dev/">SPDX</a>, an open standard</>,
    is: 'The list of every component and its version inside a file, like the list of ingredients on food.',
    proves: 'You can see what is inside each CLI archive and each image platform, and you can check that list against new vulnerability reports later, without asking us.',
    not: 'That the components are safe: an SBOM is a list, not a scan. The Helm charts have no SBOM.',
  },
  codeql: {
    tool: <><a href="https://codeql.github.com/">CodeQL</a> by GitHub</>,
    is: 'GitHub\'s code scanner. It reads Ambit\'s Go and TypeScript source code and looks for known patterns of security bugs, for example user input that reaches a command or a query without a check.',
    proves: <>The number of open alerts of any severity when the report was made. It also runs on every change to <code>main</code> and every week.</>,
    not: 'That there are no bugs that do not match a known pattern.',
  },
  govulncheck: {
    tool: <><a href="https://go.dev/doc/security/vuln/">govulncheck</a> by the Go team</>,
    is: <>The Go team's vulnerability checker. It compares Ambit's Go code and its Go libraries with the Go vulnerability database. It reports a vulnerability as <Term id="reachable">reachable</Term> only when Ambit's code actually calls the affected function.</>,
    proves: 'Whether a known Go vulnerability is in the code paths that Ambit uses. Findings in code that is never called are counted apart.',
    not: 'Anything about the images of other projects (Trivy covers those), or about vulnerabilities that are not in the database yet.',
    run: <>Check it yourself, in a checkout of the tag: <code>govulncheck ./...</code></>,
  },
  trivy: {
    tool: <><a href="https://trivy.dev/">Trivy</a> by Aqua Security, with <Term id="grype">Grype</Term> as a second opinion</>,
    is: <>Trivy scans container images for known vulnerabilities (<Term id="cve">CVEs</Term>). Ambit scans every image that the chart installs, not only its own. Each Critical and High finding must be fixed, or explained in a reviewed <Term id="vex">VEX file</Term>.</>,
    proves: 'Whether Ambit\'s own console image has a Critical or High finding. Every Critical and High finding in the other images has a reviewed statement: fixed, not affected, or affected with a dated exception.',
    not: 'That the images of other projects are free of findings. Those images come from upstream; Ambit moves to a fixed upstream release when one exists.',
    run: <>Check it yourself: <code>trivy image ghcr.io/craftsman-apps/ambit-console:&lt;version&gt;</code></>,
  },
  kubescape: {
    tool: <><a href="https://kubescape.io/">Kubescape</a>, a <Term id="cncf">CNCF</Term> project, with the <Term id="nsa-cisa">NSA/CISA hardening guide</Term></>,
    is: 'Kubescape checks Kubernetes settings against security hardening guides. Ambit scans the settings of its chart twice: with the default values, and with every optional feature on.',
    proves: <>How closely Ambit's own Kubernetes settings follow the guide. Every control that fails has a written reason in <code>security/kubescape-exceptions.json</code>.</>,
    not: 'That your cluster is hardened. It checks Ambit\'s chart, not your servers, your network or your cloud account.',
  },
  podsecurity: {
    tool: <>Standard: <a href="https://kubernetes.io/docs/concepts/security/pod-security-standards/">Kubernetes Pod Security Standards</a></>,
    is: <>Kubernetes has three built-in security levels for <Term id="pod">pods</Term>. Restricted is the strictest: a pod runs as a normal user, without extra privileges and without access to the server's own files.</>,
    proves: 'Whether every pod in Ambit\'s namespace, after the upgrade to the new release, meets the restricted level.',
    not: 'What the code inside a pod does. It checks pod settings only.',
  },
  ai: {
    tool: <>Ambit's own <Term id="attack-test">attack tests</Term>, mapped to the <a href="https://genai.owasp.org/resource/owasp-top-10-for-agentic-applications-for-2026/">OWASP Top 10 for Agentic Applications</a>, the <a href="https://github.com/OWASP/www-project-mcp-top-10">OWASP MCP Top 10</a>, the <a href="https://genai.owasp.org/top-10-for-llm-applications-2026/">OWASP Top 10 for LLM Applications</a> and <a href="https://github.com/mitre-atlas/atlas-data">MITRE ATLAS</a></>,
    is: <>Requests and cluster actions that an attacker would try, run against a real test cluster. Each case checks that Ambit refuses, records or detects the action, and each case maps to an item of a public risk list: the three OWASP lists or <Term id="mitre-atlas">MITRE ATLAS</Term>.</>,
    proves: 'For each item counted as tested, the part of the risk that passes through a gateway is tested, and every case for it passed in the report\'s run.',
    not: 'That the risk is gone. A gateway cannot stop every part of a risk: each tested item has a "not in reach" line in the mapping. These are Ambit\'s own tests mapped to the lists; OWASP and MITRE do not certify them.',
    run: <a href="/docs/attack-tests">Attack tests and the OWASP mapping: each item, its cases, and what stays out of reach</a>,
  },
  added: {
    tool: <>Ambit's measurement, on a <Term id="runner">GitHub-hosted runner</Term></>,
    is: 'The same requests are sent with Ambit and without Ambit (directly to the test model or tool), on the same cluster. The difference is the time that Ambit adds.',
    proves: 'How much time the gateway adds on a known machine, and whether a later report shows more or less.',
    not: 'The time on your cluster. Real clusters with more pods, a load balancer and real model providers differ.',
  },
  stress: {
    tool: 'Ambit\'s measurement, on a GitHub-hosted runner',
    is: <>The load is raised step by step until more than 1 % of calls fail or the <Term id="p99">99th percentile</Term> passes 1 second. The result is the last step that passed.</>,
    proves: 'What the gateway handled on this machine before it failed, and which part failed first.',
    not: 'The limit of a production cluster with more gateway replicas and more CPU.',
  },
  rollback: {
    tool: <><code>ambit upgrade</code> and Helm, on a GitHub-hosted runner</>,
    is: <>The previous release is installed, upgraded to the new release with <code>ambit upgrade</code>, and then <Term id="rollback">rolled back</Term> to the previous release. The same checks run before the upgrade, after it and after the rollback.</>,
    proves: 'An upgrade from the previous release works, and you can go back if you must.',
    not: 'Upgrades from older releases, or with your own values and parts. Read the upgrade notes of each version.',
  },
  versions: {
    tool: 'Ambit\'s version report, which reads each upstream project\'s releases and security advisories',
    is: <>Each part from another project that Ambit pins is compared with the newest upstream release on the same version line, and with the upstream <Term id="advisory">security advisories</Term> that affect the pinned version.</>,
    proves: 'How far behind upstream each part is on the day of the report, and which upstream security fixes are still open.',
    not: 'Parts that are pinned by a name or a commit without a version number cannot be compared.',
  },
};

// The restart suite grew new measurements over releases: an older report must not read claims about kill windows,
// audit-gap records, the duplicate setting or console records that it did not measure. Pick the text from the detail
// of the report and say "not measured" for what is missing.
export function explainFor(checkId: string, detail?: Record<string, any>): Explain | undefined {
  if (checkId === 'restarts') return restartsExplain(detail ?? {});
  return EXPLAIN[checkId];
}

function restartsExplain(d: Record<string, any>): Explain {
  const stops: any[] = Array.isArray(d.stops) ? d.stops : [];
  const legacy = !('allowDuplicates' in d) && typeof d.killWindowSeconds !== 'number' && !stops.some((s) => s && 'planned' in s);
  const reported: string[] = Array.isArray(d.notMeasured) ? d.notMeasured.map(String) : [];
  const tools = 'Ambit\'s measurement, on a GitHub-hosted runner';
  if (legacy) {
    const missing = reported.length ? reported : [
      'planned stop lost-record rule: not measured', 'kill window and audit-gap records: not measured',
      'duplicate policy: not measured', 'console own records: not measured',
    ];
    return {
      tool: tools,
      is: 'An older version of the restart test: while traffic runs, each part is stopped in turn (the gateway, the guard, the audit collector, ClickHouse, the console, the controller and the gateway container). The test counts failed calls, lost audit records and the time until each part is ready again. It does not measure an upgrade from a previous release.',
      proves: 'Whether each part came back without help and how long it took, and which failed calls and lost audit records the older suite recorded.',
      not: `That no audit record is lost. Ambit delivers audit records on a best-effort basis, and this suite measures the gap. It does not measure an upgrade from a previous release. Not measured in this report: ${missing.join('; ')}.`,
    };
  }
  const consoleMeasured = d.consoleAuditLossMeasured === true;
  const missingText = reported.length ? ` Not measured in this report: ${reported.join('; ')}.` : '';
  return {
    tool: tools,
    is: `While traffic runs, each part is stopped in turn: planned stops of the gateway, the guard, the collector, ClickHouse (including a 12-minute outage and a rollout of collector and ClickHouse together), the console and the controller, and kills of the gateway and collector containers. The test counts failed calls, lost audit records, the console's own records${consoleMeasured ? '' : ' (not measured in this report)'} and the time until each part is ready again, and checks the audit-gap records where measured. It does not measure an upgrade from a previous release.`,
    proves: 'Whether each part came back without help and how long it took; that planned stops lost no gateway audit records under the steady load and chart defaults of the test; and that a kill lost only records from the last 2 seconds around the container end (with 1 s tolerance for whole-second times), named by one audit-gap record whose time range covers them.',
    not: `That no audit record is ever lost. A crash can lose the last seconds (which the audit-gap record names), and delivery under memory pressure or a full queue is best effort. The console's own records are measured in a planned console stop only: one short request each 10 s does not run into the 10 s shutdown limit, so the known loss of issue 394 is not exercised. It does not measure an upgrade from a previous release.${missingText}`,
  };
}
