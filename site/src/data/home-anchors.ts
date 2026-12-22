// The sections of the old home page, and where each one is now. A link to ambitproject.dev/#<id> from outside the site keeps working:
// the home page sends the visitor to the new address (src/pages/index.tsx). The ids that the new home still has are not listed.
export const OLD_HOME_ANCHORS: Record<string, string> = {
  stack: '/stack',
  'why-ambit': '/stack#by-hand',
  'by-hand': '/stack#by-hand',
  proof: '/proven',
  problems: '/#why',
  fit: '/compare',
  'quick-start': '/#start',
  install: '/#start',
  faq: '/faq',
  new: '/audit-trail',
  agents: '/agent-control',
  control: '/access',
  prove: '/audit-trail',
  console: '/agent-control',
  deploy: '/stack',
  numbers: '/proven',
  security: '/security',
  'flow-title': '/#top',
  'marks-h': '/proven',
  'grow-h': '/proven#releases',
  // The tabs and panels of the old screenshots.
  'n-a': '/audit-trail', 'n-b': '/audit-trail', 'n-c': '/audit-trail', 'n-ta': '/audit-trail', 'n-tb': '/audit-trail', 'n-tc': '/audit-trail',
  'p1-a': '/agent-control', 'p1-b': '/agent-control', 'p1-ta': '/agent-control', 'p1-tb': '/agent-control',
  'p2-a': '/access', 'p2-b': '/access', 'p2-ta': '/access', 'p2-tb': '/access',
  'p3-a': '/audit-trail', 'p3-b': '/audit-trail', 'p3-ta': '/audit-trail', 'p3-tb': '/audit-trail',
  s1: '/agent-control', s2: '/agent-control', s3: '/agent-control', s4: '/agent-control',
  ts1: '/agent-control', ts2: '/agent-control', ts3: '/agent-control', ts4: '/agent-control',
};

// Where a link to ambitproject.dev/#<id> goes now, or undefined when the id is an id of the new home.
export function oldHomeTarget(hash: string): string | undefined {
  const id = hash.replace(/^#/, '');
  return Object.hasOwn(OLD_HOME_ANCHORS, id) ? OLD_HOME_ANCHORS[id] : undefined;
}
