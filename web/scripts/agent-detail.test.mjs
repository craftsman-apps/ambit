// The agent page's helpers (issue 482): banner lines, stop history, facts, evidence link.
import { test } from "node:test";
import assert from "node:assert/strict";
import { lastUse, agentBanners, agentHistory, agentUsable, callsAs, countedSinceNote, evidenceAvailable, evidenceHref, stateTone, toolLabel } from "../src/lib/agent-detail.ts";

const agent = (o) => ({ name: "grok-bot-x7k2pq", displayName: "Grok Bot", owner: "user09@example.com", mode: "person", platform: "grok", scope: [], connectionConsent: [],
  state: "active", rev: 1, created: "2026-11-20T09:00:00Z", createdBy: "user09@example.com", manageable: true, ...o });

test("agentBanners: an active agent with nothing wrong has none", () => {
  assert.deepEqual(agentBanners(agent({})), []);
});

test("agentBanners: a stop that is not confirmed comes first, and says a call can still be accepted", () => {
  const b = agentBanners(agent({ state: "stopping", stopRequestedAt: "2026-11-25T10:00:00Z", stopNotConfirmedAt: "2026-11-25T10:01:01Z", orphanedAt: "2026-11-24T10:00:00Z" }));
  assert.equal(b.length, 2);
  assert.match(b[0], /not confirmed on every gateway after 60 seconds \(since 2026-11-25 10:01:01 UTC\)/);
  assert.match(b[0], /a call can still be accepted/);
  assert.match(b[1], /owner of this agent left on 2026-11-24 10:00:00 UTC/);
});

test("agentBanners: a stop in progress says since when; a full stop list says so", () => {
  const b = agentBanners(agent({ state: "stopping", stopRequestedAt: "2026-11-25T10:00:00Z", stopUnlisted: true }));
  assert.match(b[0], /stop list is full/);
  assert.match(b[1], /^Stopping since 2026-11-25 10:00:00 UTC\./);
});

test("agentBanners: an orphan agent that is active keeps working for a limited time; a stopped one says it is stopped", () => {
  assert.match(agentBanners(agent({ orphanedAt: "2026-11-24T10:00:00Z" }))[0], /keeps working for a limited time/);
  assert.match(agentBanners(agent({ orphanedAt: "2026-11-24T10:00:00Z", state: "stopped" }))[0], /The agent is now stopped\./);
});

test("agentBanners: a pending itself-mode agent says its account is not ready", () => {
  assert.match(agentBanners(agent({ state: "pending", mode: "itself" }))[0], /service account of this agent is not ready yet/);
});

test("agentHistory: oldest first, with the measured seconds of the stop", () => {
  const h = agentHistory(agent({ stopRequestedAt: "2026-11-25T10:00:00Z", stoppedAt: "2026-11-25T10:00:05Z", state: "stopped" }));
  assert.deepEqual(h.map((r) => r.at), ["2026-11-20T09:00:00Z", "2026-11-25T10:00:00Z", "2026-11-25T10:00:05Z"]);
  assert.match(h[0].text, /^Created by user09@example\.com\./);
  assert.match(h[2].text, /5 seconds after the request \(measured\)/);
});

test("agentHistory: a never-stopped agent has only its creation; an orphan agent has the owner's leaving", () => {
  assert.equal(agentHistory(agent({})).length, 1);
  assert.match(agentHistory(agent({ orphanedAt: "2026-11-24T10:00:00Z" }))[1].text, /owner left/);
});

test("agentHistory: a stop that was not confirmed shows that row only when it happened", () => {
  assert.equal(agentHistory(agent({ state: "stopped", stopRequestedAt: "2026-11-25T10:00:00Z", stoppedAt: "2026-11-25T10:00:05Z" })).some((r) => /Not confirmed/.test(r.text)), false);
  assert.equal(agentHistory(agent({ state: "stopped", stopRequestedAt: "2026-11-25T10:00:00Z", stopNotConfirmedAt: "2026-11-25T10:01:00Z", stoppedAt: "2026-11-25T10:01:30Z" })).some((r) => /Not confirmed/.test(r.text)), true);
});

test("callsAs: a person's agent calls as its owner; an itself-mode agent as its service account", () => {
  assert.deepEqual(callsAs(agent({})), { text: "user09@example.com (its owner, with the owner's access)", serviceAccount: false });
  assert.deepEqual(callsAs(agent({ mode: "itself", identity: "crm-bot@svc.ambit.internal" })), { text: "crm-bot@svc.ambit.internal", serviceAccount: true });
});

test("evidence: only an admin, and only once a stop was requested", () => {
  assert.equal(evidenceAvailable(agent({ state: "stopped" }), true), true);
  assert.equal(evidenceAvailable(agent({ state: "stopping" }), true), true);
  assert.equal(evidenceAvailable(agent({ state: "stopped" }), false), false);
  assert.equal(evidenceAvailable(agent({ state: "active" }), true), false);
  assert.equal(evidenceHref("a b"), "/api/evidence/agent-stop/a%20b.zip");
});

test("agentUsable and stateTone", () => {
  assert.equal(agentUsable(agent({}), true), true);
  assert.equal(agentUsable(agent({}), false), false);
  assert.equal(agentUsable(agent({ state: "stopped" }), true), false);
  assert.deepEqual(["active", "stopping", "stopped"].map(stateTone), ["ok", "warn", "plain"]);
});

test("toolLabel: server and tool, or the tool alone", () => {
  assert.equal(toolLabel({ server: "crm", tool: "read_contact" }), "crm · read_contact");
  assert.equal(toolLabel({ server: "", tool: "ping" }), "ping");
});

test("the page never promises that no call is accepted after a stop", () => {
  const all = [agent({ state: "stopping", stopRequestedAt: "2026-11-26T09:00:00Z", stopNotConfirmedAt: "2026-11-26T09:01:00Z", stopUnlisted: true }),
    agent({ state: "stopping", stopRequestedAt: "2026-11-26T09:00:00Z" }), agent({ state: "stopped", stopRequestedAt: "2026-11-26T09:00:00Z", stoppedAt: "2026-11-26T09:00:08Z" })];
  assert.doesNotMatch(JSON.stringify(all.map((a) => [agentBanners(a), agentHistory(a)])), /zero|no call|0 calls/i);
});

test("countedSinceNote: only when the counting began inside the period", () => {
  const now = new Date("2026-12-05T10:00:00Z"); // the 30 days are 2026-11-06 to 2026-12-05
  assert.equal(countedSinceNote("2026-11-06", 30, now), null);
  assert.equal(countedSinceNote("2026-01-01", 30, now), null);
  assert.match(countedSinceNote("2026-12-04", 30, now), /counted since 2026-12-04/);
  assert.equal(countedSinceNote(undefined, 30, now), null);
});

test("lastUse: the audit trail's time wins; without it the newest key's time, with its source; else nothing", () => {
  const keys = [{ lastUsed: "2026-11-23T07:00:00Z" }, { lastUsed: null }, { lastUsed: "2026-11-24T08:00:00Z" }];
  assert.deepEqual(lastUse({ lastUsed: "2026-11-25T09:00:00Z" }, keys), { at: "2026-11-25T09:00:00Z", source: "audit" });
  assert.deepEqual(lastUse({ lastUsed: null }, keys), { at: "2026-11-24T08:00:00Z", source: "keys" });
  assert.deepEqual(lastUse(undefined, keys), { at: "2026-11-24T08:00:00Z", source: "keys" });
  assert.equal(lastUse({ lastUsed: null }, [{ lastUsed: null }]), null);
  assert.equal(lastUse(undefined, undefined), null);
  // by instant, not as text: the offsets differ (05:55 UTC is older than 06:05 UTC)
  assert.equal(lastUse(undefined, [{ lastUsed: "2026-11-01T01:55:00-04:00" }, { lastUsed: "2026-11-01T01:05:00-05:00" }]).at, "2026-11-01T01:05:00-05:00");
});
