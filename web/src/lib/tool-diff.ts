// The approval screen's text helpers (issue 668). A field value comes from the console as JSON text, and it stays text: it is never
// parsed as a whole, so a number keeps every digit that the approval covers.

// Lays out JSON text over lines (two spaces per level) without parsing it: a string is cut out by its quotes, the rest is copied.
// A string value is shown as itself (the text of the description), not as its JSON form, when it is the whole value.
export function prettyJSON(text: string): string[] {
  const t = text.trim();
  if (t.startsWith('"')) {
    try { return String(JSON.parse(t)).split("\n"); } catch { /* not a plain string: lay it out below */ }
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
