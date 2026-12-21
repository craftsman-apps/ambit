// The title, h1 and meta description of a report page. Plain TypeScript, so the node test can import it.
export const reportTitle = (version: string) => `Ambit Proven report: v${version}`;
export const reportDescription = (version: string) =>
  `${reportTitle(version)}. The results of every check of this release: security, performance, reliability and upstream versions.`;
// The title and meta description of the overview at /proven.
export const OVERVIEW_TITLE = 'Ambit Proven: every check explained, with the results';
export const OVERVIEW_DESCRIPTION = 'Ambit Proven is the set of public checks of Ambit. Each check in plain words: what it is, what it proves, what it does not, the tool and the result.';
