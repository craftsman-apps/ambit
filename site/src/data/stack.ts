// The versions of the parts that the charts of this build pin (docusaurus.config.ts reads them and passes them as customFields.stack).
export type StackVersions = {
  agentgateway: string;
  toolhive: string;
  dex: string;
  hydra: string;
  ratelimit: string;
  valkey: string;
  otel: string;
  clickhouse: string;
  gatewayApi: string;
};
