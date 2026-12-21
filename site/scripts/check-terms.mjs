// After `npm run build`: the term notes of every built page are valid. A term note is <button class="term" data-term="id"
// popovertarget="..."> plus <span class="tn" id="..." popover>. Usage: node scripts/check-terms.mjs build
// (npm runs it as postbuild). An unknown id already fails the build while the page renders (src/components/terms/Term.ts).
import {readFileSync, readdirSync} from 'node:fs';
import {join} from 'node:path';
import {fileURLToPath} from 'node:url';

// The problems of one built page, as plain sentences: a term inside a link, a term that is a note twice, a note without its target.
export function termProblems(html) {
  const out = [];
  for (const m of html.matchAll(/<a\b[^>]*>([\s\S]*?)<\/a>/gi)) {
    const bad = /<button\b[^>]*\bdata-term="([^"]+)"/i.exec(m[1]);
    if (bad) out.push(`the term "${bad[1]}" is inside a link`);
  }
  const ids = [...html.matchAll(/<button\b[^>]*\bdata-term="([^"]+)"/gi)].map((m) => m[1]);
  for (const id of new Set(ids.filter((id, i) => ids.indexOf(id) !== i))) out.push(`the term "${id}" is a note more than once; only its first use is a note`);
  for (const m of html.matchAll(/<button\b[^>]*\bpopovertarget="([^"]+)"/gi)) {
    if (!html.includes(`id="${m[1]}"`)) out.push(`the note ${m[1]} is missing`);
  }
  return out;
}

function pages(dir) {
  return readdirSync(dir, {withFileTypes: true, recursive: true})
    .filter((e) => e.isFile() && e.name.endsWith('.html'))
    .map((e) => join(e.parentPath, e.name));
}

export function checkTermBuild(buildDir) {
  const problems = [];
  for (const file of pages(buildDir)) {
    for (const p of termProblems(readFileSync(file, 'utf8'))) problems.push(`${file.slice(buildDir.length + 1)}: ${p}`);
  }
  return problems;
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const problems = checkTermBuild(process.argv[2] ?? 'build');
  if (problems.length) {
    console.error(problems.join('\n'));
    process.exit(1);
  }
  console.log('every term note is valid: not inside a link, once per page, with its note');
}
