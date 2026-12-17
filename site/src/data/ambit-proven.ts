// The Ambit Proven mark strip reads site/src/data/ambit-proven.json. The file is generated from the release report by
// AP10 later; until then it holds the values the owner approved in round 5.
// Shape of site/src/data/ambit-proven.json:
// { version: string, checkedAt: string, marks: [{ id: string, label: string, value: string, detail: string, href: string }] }
// A mark with an empty value is not rendered, and the strip has at most 8 marks.

export type ProvenMark = {id: string; label: string; value: string; detail: string; href: string};
export type ProvenData = {version: string; checkedAt: string; marks: ProvenMark[]};

export const MAX_MARKS = 8;

export function shownMarks(data: ProvenData): ProvenMark[] {
  return data.marks.filter((mark) => mark.value.trim() !== '').slice(0, MAX_MARKS);
}

export function reportPath(version: string): string {
  return `/proven/v${version}`;
}
