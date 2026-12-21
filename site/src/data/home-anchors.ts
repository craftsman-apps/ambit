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
};
