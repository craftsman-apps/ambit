// Build-time content helpers for the Blog plugin (docusaurus.config.ts processBlogPosts).
// A post with a "## Questions" (or "## FAQ") section gets its questions in metadata.faq, so the post page can add
// FAQPage structured data that matches the visible text. A post without such a section gets none.

const plain = (s) => s
  .replace(/!\[([^\]]*)\]\([^)]*\)/g, '$1')
  .replace(/\[([^\]]+)\]\([^)]*\)/g, '$1')
  .replace(/<([^>\s]+)>/g, '$1')
  .replace(/`([^`]+)`/g, '$1')
  .replace(/\*\*([^*]+)\*\*/g, '$1')
  .replace(/(^|\s)[*_]([^*_]+)[*_](\s|$)/g, '$1$2$3')
  .replace(/\s+/g, ' ')
  .trim();

export function extractFaq(content) {
  const text = String(content).replace(/^---\r?\n[\s\S]*?\r?\n---\r?\n/, '');
  const heading = /^##\s+(?:Questions|FAQ)\s*$/im.exec(text);
  if (!heading) return [];
  const rest = text.slice(heading.index + heading[0].length);
  const next = rest.search(/^##\s+/m);
  const section = next === -1 ? rest : rest.slice(0, next);
  const items = [];
  let current = null;
  for (const rawLine of section.split(/\r?\n/)) {
    const line = rawLine.trim();
    const q = line.match(/^\*\*(.+?)\*\*$/);
    if (q && q[1].trim().endsWith('?')) {
      if (current && current.a.length) items.push(current);
      current = {q: plain(q[1]), a: []};
      continue;
    }
    if (!current) continue;
    if (line === '') { if (current.a.length) current.a.push(''); continue; }
    current.a.push(line);
  }
  if (current && current.a.length) items.push(current);
  return items
    .map(({q, a}) => ({q, a: plain(a.join(' '))}))
    .filter(({q, a}) => q && a);
}

// Docusaurus blog plugin option processBlogPosts. Keeps the default order and fields, adds metadata.faq when present.
export function attachBlogFaq({blogPosts}) {
  return blogPosts.map((post) => {
    const faq = extractFaq(post.content);
    return faq.length ? {...post, metadata: {...post.metadata, faq}} : post;
  });
}
