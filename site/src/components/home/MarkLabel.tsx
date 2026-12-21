import {Fragment} from 'react';
import type {ReactNode} from 'react';
import {Term} from '../terms/Term.ts';

// The words of a mark's label (src/data/ambit-proven.json) that have a term note, by mark id: [the words, the term id].
const WORDS: Record<string, [string, string][]> = {
  scorecard: [['OpenSSF Scorecard', 'scorecard']],
  slsa: [['SLSA', 'slsa']],
  sigstore: [['Sigstore', 'sigstore']],
  trivy: [['Trivy', 'trivy']],
  govulncheck: [['govulncheck', 'govulncheck']],
  kubescape: [['Kubescape', 'kubescape'], ['NSA/CISA', 'nsa-cisa']],
  'owasp-agentic': [['OWASP Agentic Top 10', 'owasp-agentic']],
};

// A mark's label, with a term note on the words that need one. A label without a known word is plain text.
export default function MarkLabel({id, label}: {id: string; label: string}): ReactNode {
  let parts: ReactNode[] = [label];
  for (const [words, term] of WORDS[id] ?? []) {
    parts = parts.flatMap((part) => {
      if (typeof part !== 'string' || !part.includes(words)) return [part];
      const [before, ...rest] = part.split(words);
      return [before, <Term id={term} key={term}>{words}</Term>, rest.join(words)];
    });
  }
  return <>{parts.map((p, i) => <Fragment key={i}>{p}</Fragment>)}</>;
}
