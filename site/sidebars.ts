import type {SidebarsConfig} from '@docusaurus/plugin-content-docs';
const sidebars: SidebarsConfig = {
  docs: [
    'index',
    {type: 'category', label: 'Getting started', collapsed: false, items: ['mcp-gateway', 'ai-gateway-stack', 'quick-start', 'guides/coding-tools', 'concepts', 'console', 'install']},
    {type: 'category', label: 'Guides', collapsed: false, items: [
      'guides/models-per-team', 'guides/console', 'guides/mcp-apps', 'guides/request-an-app', 'guides/claude-desktop', 'guides/claude-desktop-mcp', 'guides/spending-limits', 'guides/someone-leaves', 'guides/access-review', 'guides/audit-only', 'guides/sandbox-openshell',
    ]},
    {type: 'category', label: 'Use cases', collapsed: true, items: [
      'use-cases/audit-ai-agent-tool-calls', 'use-cases/offboard-people-and-ai-agents', 'use-cases/control-ai-spend-by-team', 'use-cases/cut-agent-token-spend', 'use-cases/soc2-iso-27001-eu-ai-act-mapping',
    ]},
    {type: 'category', label: 'Hosted agents (experimental)', collapsed: true, items: [
      'guides/agents/grok-bot', 'guides/agents/copilot-studio', 'guides/agents/agentcore', 'guides/agents/cloudflare', 'guides/oauth-mcp-client',
    ]},
    {type: 'category', label: 'Compare', collapsed: true, items: ['compare/litellm', 'compare/agentgateway', 'compare/toolhive']},
    {type: 'category', label: 'Reference', collapsed: false, items: [
      'cli', 'install-by-hand', 'providers', 'api-keys', 'agents', 'front-door', 'oauth', 'service-accounts', 'presets', 'budgets', 'routing', 'usage', 'savings', 'offboarding', 'notifications', 'alerts', 'compliance', 'attack-tests', 'audit', 'mcp-protocol', 'performance', 'upgrading',
    ]},
  ],
};
export default sidebars;
