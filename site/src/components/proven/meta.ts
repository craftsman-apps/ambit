// The title, h1 and meta description of a report page. Plain TypeScript, so the node test can import it.
export const reportTitle = (version: string) => `Ambit Proven report: v${version}`;
export const reportDescription = (version: string) =>
  `${reportTitle(version)}. The results of every check of this release: security, performance, reliability and upstream versions.`;
