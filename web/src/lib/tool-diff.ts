// The approval screen's text helpers (issue 668). A field value comes from the console as JSON text, and it stays text: it is never
// parsed as a whole, so a number keeps every digit that the approval covers.

// Characters that change what a reader sees without being seen: controls, zero-width and direction marks, line and paragraph separators,
// the byte order mark, and the "tag" characters. They are shown as \u{...}, so that two texts that look the same but differ are not shown
// as the same, and text cannot be reordered on the screen (an approval covers the exact text).
// eslint-disable-next-line no-misleading-character-class
const hidden = /[\u0000-\u0008\u000B-\u001F\u007F-\u00A0\u00AD\u034F\u061C\u115F\u1160\u1680\u17B4\u17B5\u180B-\u180F\u2000-\u200F\u2028-\u202F\u205F-\u206F\u2800\u3000\u3164\uFE00-\uFE0F\uFEFF\uFFA0\uFFF9-\uFFFB]|\uDB40[\uDC00-\uDFFF]/g;
export const showHidden = (s: string): string => s.replace(hidden, (c) => `\\u{${c.codePointAt(0)!.toString(16).toUpperCase()}}`);

// A string that stands for itself in plain text: not empty, no space at either end, and not a word that reads as a JSON value (null, true,
// a number), so that the string "null" is not shown as the value null.
const plain = (v: string) => v !== "" && v === v.trim() && !/^(null|true|false|-?\d[\d.eE+-]*)$/.test(v);

// Lays out JSON text over lines (two spaces per level) without parsing it: a string is cut out by its quotes, the rest is copied.
// A string value is shown as itself (the text of the description), not as its JSON form, when it is the whole value and reads the same.
export function prettyJSON(text: string): string[] {
  return layOut(text).map(showHidden);
}

function layOut(text: string): string[] {
  const t = text.trim();
  if (t.startsWith('"')) {
    try {
      const v = JSON.parse(t) as string;
      if (plain(v)) return v.split("\n");
    } catch { /* not a plain string: lay it out below */ }
  }
  const lines: string[] = [];
  let line = "";
  let depth = 0;
  const flush = () => { if (line.trim() !== "") lines.push(line); line = "  ".repeat(depth); };
  for (let i = 0; i < t.length; i++) {
    const c = t[i]!;
    if (c === '"') {
      let j = i + 1;
      while (j < t.length && t[j] !== '"') j += t[j] === "\\" ? 2 : 1;
      line += t.slice(i, j + 1);
      i = j;
    } else if (c === "{" || c === "[") {
      const close = c === "{" ? "}" : "]";
      if (t[i + 1] === close) { line += c + close; i++; continue; }
      line += c; depth++; flush();
    } else if (c === "}" || c === "]") {
      depth = Math.max(0, depth - 1); flush(); line += c;
    } else if (c === ",") {
      line += c; flush();
    } else if (c === ":") {
      line += ": ";
    } else if (c !== " " && c !== "\n" && c !== "\t" && c !== "\r") {
      line += c;
    }
  }
  if (line.trim() !== "") lines.push(line);
  return lines;
}

export type DiffLine = { kind: "same" | "add" | "del"; text: string };

// A line diff (longest common subsequence). Above a size that would be slow it shows all the old lines removed and all the new ones added:
// the whole change is still shown, only not matched up.
export function lineDiff(was: string[], now: string[], maxCells = 4_000_000): DiffLine[] {
  // The lines that both have at the start and at the end are the same; only what is between is compared.
  let head = 0;
  while (head < was.length && head < now.length && was[head] === now[head]) head++;
  let tail = 0;
  while (tail < was.length - head && tail < now.length - head && was[was.length - 1 - tail] === now[now.length - 1 - tail]) tail++;
  if (head + tail > 0) {
    const same = (l: string[]): DiffLine[] => l.map((text) => ({ kind: "same" as const, text }));
    return [...same(was.slice(0, head)), ...lineDiff(was.slice(head, was.length - tail), now.slice(head, now.length - tail), maxCells), ...same(was.slice(was.length - tail))];
  }
  if (was.length * now.length > maxCells) return [...was.map((text) => ({ kind: "del" as const, text })), ...now.map((text) => ({ kind: "add" as const, text }))];
  const m = was.length;
  const n = now.length;
  const len = Array.from({ length: m + 1 }, () => new Uint32Array(n + 1));
  for (let i = m - 1; i >= 0; i--) for (let j = n - 1; j >= 0; j--) len[i]![j] = was[i] === now[j] ? len[i + 1]![j + 1]! + 1 : Math.max(len[i + 1]![j]!, len[i]![j + 1]!);
  const out: DiffLine[] = [];
  let i = 0;
  let j = 0;
  while (i < m && j < n) {
    if (was[i] === now[j]) { out.push({ kind: "same", text: was[i]! }); i++; j++; }
    else if (len[i + 1]![j]! >= len[i]![j + 1]!) out.push({ kind: "del", text: was[i++]! });
    else out.push({ kind: "add", text: now[j++]! });
  }
  while (i < m) out.push({ kind: "del", text: was[i++]! });
  while (j < n) out.push({ kind: "add", text: now[j++]! });
  return out;
}

export const fieldLabel = (name: string): string =>
  name === "inputSchema" ? "Input schema" : name === "outputSchema" ? "Output schema" : name === "invalid" ? "Fields that could not be read"
    : name.startsWith("annotations.") ? `Annotation ${name.slice("annotations.".length)}` : name === "description" ? "Description" : name === "title" ? "Title" : name;

export type DiffRow = DiffLine | { kind: "skip"; count: number };

// Only the changed lines with `context` lines around them; each run of the other lines is one "skip" row (one row for the whole text when
// no line changed).
export function collapseDiff(lines: DiffLine[], context = 3): DiffRow[] {
  const keep = lines.map(() => false);
  lines.forEach((l, i) => {
    if (l.kind !== "same") for (let j = Math.max(0, i - context); j <= Math.min(lines.length - 1, i + context); j++) keep[j] = true;
  });
  const out: DiffRow[] = [];
  let skipped = 0;
  lines.forEach((l, i) => {
    if (keep[i]) {
      if (skipped) out.push({ kind: "skip", count: skipped });
      skipped = 0;
      out.push(l);
    } else skipped++;
  });
  if (skipped) out.push({ kind: "skip", count: skipped });
  return out;
}

export const diffCounts = (lines: DiffLine[]): { added: number; removed: number } => ({
  added: lines.filter((l) => l.kind === "add").length, removed: lines.filter((l) => l.kind === "del").length,
});
