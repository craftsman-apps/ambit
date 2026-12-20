// Rehype plugin for the Blog posts and the stack page only: wrap every rendered table in a focusable, labelled scroll
// region (<div class="table-scroll" role="region" tabindex="0" aria-label="Table: ...">), following the homepage
// table style. A keyboard user can tab to a wide table and scroll it sideways; the label names the closest heading
// above it. Options.files lists the file path suffixes (or parts) the plugin applies to; other files are unchanged.

function textOf(node) {
  if (!node) return '';
  if (node.type === 'text') return node.value ?? '';
  if (!Array.isArray(node.children)) return '';
  return node.children.map(textOf).join('');
}

export default function rehypeScrollTables(options = {}) {
  const files = options.files ?? [];
  return (tree, file) => {
    const path = String(file?.path ?? '').replace(/\\/g, '/');
    if (!files.some((part) => path.endsWith(part) || path.includes(part))) return;
    const state = {heading: ''};
    const walk = (node) => {
      if (!node || !Array.isArray(node.children)) return;
      for (let i = 0; i < node.children.length; i++) {
        const child = node.children[i];
        if (child.type === 'element' && /^h[1-6]$/.test(child.tagName)) {
          state.heading = textOf(child).replace(/\s+/g, ' ').trim();
        }
        if (child.type === 'element' && child.tagName === 'table') {
          const label = state.heading ? `Table: ${state.heading}` : 'Table';
          node.children[i] = {
            type: 'element',
            tagName: 'div',
            properties: {
              className: ['table-scroll'],
              tabIndex: 0,
              role: 'region',
              'aria-label': label,
            },
            children: [child],
          };
          continue;
        }
        walk(child);
      }
    };
    walk(tree);
  };
}
