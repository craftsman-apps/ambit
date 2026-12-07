- Audit-only mode: when an AccessRule changes while a change in audit-only mode waits for agentgateway, the controller
  starts the change again from the current rules. Before it relaxes the authorization, it also checks that no Model,
  ModelRouter, Budget, classifier key or access-log base changed since the change started, and that agentgateway accepted the access log.
