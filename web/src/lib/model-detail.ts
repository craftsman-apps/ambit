// What is special to a model: its rules, banner, key source, and the test call. Pure, so `node --test` runs it.
import type { RuleView } from "@/api";
import { ruleWho, shellUrl, sq, type RuleUse } from "./detail.ts"; // relative with .ts: node --test cannot resolve the @/ alias

export const rulesNamingModel = (rules: RuleView[], model: string): RuleUse[] =>
  rules.filter((r) => r.models.includes(model)).map((r) => ({ rule: r.name, what: "this model", who: ruleWho(r) }));

const addressHasUserInfo = (address: string) => /^https?:\/\/[^/?#\s]*@/i.test(address);

export const modelProblems = (m: { ready: string; message?: string; baseURL?: string; additionalBaseURLs?: string[] }): string[] => {
  const out: string[] = [];
  if (m.ready === "False") out.push(`Degraded: ${m.message || "the model is not ready"}`);
  if ((m.baseURL && addressHasUserInfo(m.baseURL)) || (m.additionalBaseURLs ?? []).some(addressHasUserInfo))
    out.push("A base URL contains a user name or password. Change spec.baseURL or spec.additionalEndpoints[].baseURL of this Model to the same address without them, and replace the password at the vendor.");
  return out;
};

// The one-line reason the Models list shows under a Degraded status (a pure string, so the table stays short).
export const degradedReason = (m: { ready: string; message?: string }) => m.ready === "False" ? m.message || "not ready" : "";

// Where the key of a model comes from; the value is never shown.
export const keySource = (m: { keySecret?: string; consoleKey?: boolean }) =>
  m.keySecret ? (m.consoleKey ? `Secret ${m.keySecret}, created by the console` : `Secret ${m.keySecret}, managed outside the console`) : "The gateway's cloud identity";

// The test call under "Test this model". The key is typed hidden, never put in the text; the model is the name clients
// send, never the object name.
export const modelSnippet = (llm: string, clientName: string) =>
  `read -s KEY; echo    # paste the ambit_ key, press Enter (it is not shown)\n\n` +
  `curl -s -w '\\nHTTP %{http_code}\\n' ${shellUrl(llm + "/v1/chat/completions")} \\\n` +
  `  -H "Authorization: Bearer $KEY" -H 'Content-Type: application/json' \\\n` +
  `  -d '${sq(JSON.stringify({ model: clientName, max_tokens: 50, messages: [{ role: "user", content: "Say hello in five words." }] }))}'`;

export const modelResults: { code: string; means: string }[] = [
  { code: "200", means: "It works. The call is in Audit." },
  { code: "401", means: "The key is wrong, expired, or has no model scope." },
  { code: "403 or unknown model", means: "No access rule allows this model for the key's owner." },
  { code: "502 or a provider error", means: "The provider refused the call: a wrong model ID or no credit." },
];

// What the test button says about itself, or why it is off.
export const modelTestNote = (on: boolean | undefined, wireName: string): string =>
  !on ? "The test button is off on this installation. Use the test snippet below."
    : wireName.includes("*") ? "This model is a pattern (a wildcard), so the console has no one model name to send. Use the test snippet below."
    : "The console makes a key for you that works only for this model. It sends one small call, uses the key once and deletes it, and the key stops working after 5 minutes at the latest. The call may cost a few tokens. You see the first line of the answer. The call is in Audit, marked Console test.";
