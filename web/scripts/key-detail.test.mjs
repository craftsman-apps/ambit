// The key pages' helpers (issue 483): kinds, notes, filters, settings and the History in words, for each action.
import { test } from "node:test";
import assert from "node:assert/strict";
import { accountName, accountNameOf, keyIdOf, actionCodes, countText, dayTime, eventsOfKey, filterHistory, filterKeys, historyRows, keyKind, keyNotes, pageCount, pageOf, settingsChange, settingsGroups, unusedDays } from "../src/lib/key-detail.ts";

const NOW = Date.parse("2026-12-05T12:00:00Z");
const key = (o) => ({ id: "aaaaaaaaaaaa", name: "my laptop", prefix: "ambit_ab12", scope: "both", created: "2026-11-01T09:00:00Z", expires: "2027-02-01T09:00:00Z", until: "2027-02-01T09:00:00Z",
  lastUsed: "2026-12-04T09:00:00Z", status: "active", stopsBecause: "end-date", ...o });
const ev = (o) => ({ at: "2026-12-04T06:17:44Z", actor: "user01@example.com", action: "create", keyId: "aaaaaaaaaaaa", email: "user01@example.com", detail: "", ...o });
const one = (e, keys = []) => historyRows([e], keys)[0];

test("dayTime is one line: date, hour and minute, UTC", () => assert.equal(dayTime("2026-12-04T06:17:44Z"), "2026-12-04 06:17 UTC"));

test("keyKind: agent first, then service account by its identity, else personal", () => {
  assert.equal(keyKind(key({ agent: "grok-bot", owner: "ci@svc.ambit.internal" })), "agent");
  assert.equal(keyKind(key({ owner: "ci-deploy@svc.ambit.internal" })), "service account");
  assert.equal(keyKind(key({ owner: "a@example.com" })), "personal");
  assert.equal(keyKind(key({})), "personal");
  assert.equal(accountName("ci-deploy@svc.ambit.internal"), "ci-deploy");
  assert.equal(accountName("a@example.com"), undefined);
});

test("keyIdOf and accountNameOf: only an ID or a name passes; a key in an address is not echoed", () => {
  assert.equal(keyIdOf("abcdefghij23"), "abcdefghij23");
  for (const bad of ["ambit_" + "Q".repeat(43), "ABCDEFGHIJ23", "abcdefghij2", "abcdefghij234", "abcdefghij18", "", undefined, 5]) assert.equal(keyIdOf(bad), undefined, String(bad));
  assert.equal(accountNameOf("ci-deploy-2"), "ci-deploy-2");
  for (const bad of ["CI", "a b", "ambit_" + "Q".repeat(43), "x".repeat(61), "", undefined]) assert.equal(accountNameOf(bad), undefined, String(bad));
});

test("unusedDays: from the last use, from the creation when never used, nothing when the console cannot tell or the key stopped", () => {
  assert.equal(unusedDays(key({ lastUsed: "2026-10-31T12:00:00Z" }), true, NOW), 35);
  assert.equal(unusedDays(key({ lastUsed: null, created: "2026-11-05T12:00:00Z" }), true, NOW), 30);
  assert.equal(unusedDays(key({ lastUsed: null }), false, NOW), null);
  assert.equal(unusedDays(key({ status: "stopped" }), true, NOW), null);
});

test("keyNotes: Stops soon with the reason, Not used for N days, and the lowered end date", () => {
  assert.deepEqual(keyNotes(key({}), true, NOW), []);
  assert.deepEqual(keyNotes(key({ status: "stops-soon", stopsBecause: "inactivity" }), true, NOW), ["Stops soon: its owner has not signed in"]);
  assert.deepEqual(keyNotes(key({ status: "stops-soon" }), true, NOW), ["Stops soon: its end date comes"]);
  assert.deepEqual(keyNotes(key({ lastUsed: "2026-10-01T12:00:00Z" }), true, NOW), ["Not used for 65 days"]);
  assert.deepEqual(keyNotes(key({ lastUsed: "2026-10-01T12:00:00Z" }), false, NOW), []);
  assert.deepEqual(keyNotes(key({ exposed: "2026-12-01T00:00:00Z" }), true, NOW), ["End date lowered: its issuer was offboarded"]);
});

test("filterKeys: kind, status, owner and the key name; the count says shown of total", () => {
  const keys = [
    key({ id: "a", name: "My Laptop", owner: "ana@example.com" }),
    key({ id: "b", name: "gha-2026-12", owner: "ci-deploy@svc.ambit.internal", status: "stops-soon" }),
    key({ id: "c", name: "bot key", owner: "bob@example.com", agent: "grok-bot", status: "stopped" }),
  ];
  const f = (o) => filterKeys(keys, { kind: "", status: "", owner: "", q: "", ...o }).map((k) => k.id);
  assert.deepEqual(f({}), ["a", "b", "c"]);
  assert.deepEqual(f({ kind: "service account" }), ["b"]);
  assert.deepEqual(f({ kind: "agent" }), ["c"]);
  assert.deepEqual(f({ kind: "personal" }), ["a"]);
  assert.deepEqual(f({ status: "stopped" }), ["c"]);
  assert.deepEqual(f({ owner: "EXAMPLE.com" }), ["a", "c"]);
  assert.deepEqual(f({ q: "laptop" }), ["a"]);
  assert.deepEqual(f({ q: "  GHA " }), ["b"]);
  assert.deepEqual(f({ kind: "personal", q: "bot" }), []);
  assert.equal(countText(3, 3), "3 keys");
  assert.equal(countText(1, 1), "1 key");
  assert.equal(countText(1, 3), "1 of 3 keys");
});

test("settingsGroups: two groups, every value in words, the Helm value names", () => {
  const [p, s] = settingsGroups({ enabled: true, inactivityDays: 30, maxDays: 365, serviceAccounts: { enabled: false, maxDays: 90, exposureDays: 0 } });
  assert.equal(p.title, "Personal keys");
  assert.deepEqual(p.rows, [["Status", "On"], ["Inactivity limit", "30 days without a console sign-in"], ["Longest end date", "365 days"]]);
  assert.deepEqual(p.values, ["apiKeys.enabled", "apiKeys.inactivityDays", "apiKeys.maxDays"]);
  assert.equal(s.title, "Service account keys");
  assert.deepEqual(s.rows, [["Status", "Off: their keys are refused"], ["Longest end date", "90 days"], ["After the issuer is offboarded", "The key stops at once"]]);
  assert.deepEqual(s.values, ["serviceAccounts.enabled", "serviceAccounts.maxDays", "serviceAccounts.exposureDays"]);
  assert.equal(settingsGroups({ enabled: false, inactivityDays: 1, maxDays: 30 }).length, 1); // an older answer has no service account settings
  assert.equal(settingsGroups({ enabled: false, inactivityDays: 1, maxDays: 30 })[0].rows[0][1], "Off: every key is refused");
  assert.equal(settingsGroups({ enabled: true, inactivityDays: 1, maxDays: 30, serviceAccounts: { enabled: true, maxDays: 30, exposureDays: 7 } })[1].rows[2][1], "The key stops within 7 days");
});

const settingsLine = (inact, sa = "serviceAccounts.exposureDays=7") => `enabled=true inactivityDays=${inact} maxDays=365 serviceAccounts.enabled=true serviceAccounts.maxDays=90 ${sa}`;
test("settingsChange: only what changed, with the old and the new value; the first record lists everything", () => {
  assert.equal(settingsChange(settingsLine(14), settingsLine(30)), "Inactivity limit 30 days → 14 days");
  assert.equal(settingsChange(settingsLine(14, "serviceAccounts.exposureDays=0"), settingsLine(30)), "Inactivity limit 30 days → 14 days; After the issuer is offboarded, the key stops within 7 days → at once");
  assert.equal(settingsChange(settingsLine(30), settingsLine(30)), "No value changed");
  assert.match(settingsChange(settingsLine(30)), /^Personal keys on; Inactivity limit 30 days; Longest end date 365 days; Service accounts on;/);
  assert.equal(settingsChange("enabled=false", "enabled=true"), "Personal keys on → off");
});

// ---- the History, for each action ----

test("history: create, with the key's name and prefix from the live list, else from the event, else the ID", () => {
  const r = one(ev({}), [key({})]);
  assert.deepEqual([r.when, r.action, r.who, r.keyName, r.keyPrefix, r.owner, r.detail], ["2026-12-04 06:17 UTC", "Key created", "user01@example.com", "my laptop", "ambit_ab12", "user01@example.com", ""]);
  const gone = one(ev({ keyName: "old one", keyPrefix: "ambit_zz99" }));
  assert.deepEqual([gone.keyName, gone.keyPrefix, gone.keyId], ["old one", "ambit_zz99", "aaaaaaaaaaaa"]);
  assert.equal(one(ev({})).keyName, ""); // an event from before 0.7.0 of a key that is gone: the page shows the ID
});

test("history: create by the command line says so, with the computer, the address and the forwarded header (not verified)", () => {
  const detail = JSON.stringify({ via: "cli", machine: "dev-box", name: "cli key", scope: "both", days: 90, request: "req123", from: "10.0.0.7", forwardedFor: "203.0.113.5" });
  const r = one(ev({ detail }));
  assert.equal(r.action, "Key created from the command line");
  assert.equal(r.detail, "Key name: cli key; Scope: LLM and MCP; End date in 90 days; Computer: dev-box; Request: req123; Asked from: 10.0.0.7; Forwarded for (not verified): 203.0.113.5");
  assert.equal(one(ev({ detail: JSON.stringify({ via: "cli", from: "10.0.0.7", forwardedFor: "" }) })).detail, "Asked from: 10.0.0.7"); // an empty header is left out
});

const cli = { machine: "dev-box", name: "cli key", scope: "mcp", days: 30, request: "req123", from: "10.0.0.7", forwardedFor: "203.0.113.5" };
for (const [code, words] of [["cli-signin-open", "Command-line sign-in opened"], ["cli-signin-confirm", "Command-line sign-in confirmed"], ["cli-signin-deny", "Command-line sign-in denied"]]) {
  test(`history: ${code}`, () => {
    const r = one(ev({ action: code, keyId: "", email: "", detail: JSON.stringify({ via: "cli", ...cli }) }));
    assert.equal(r.action, words);
    assert.equal(r.owner, "user01@example.com"); // the person who opened or decided
    assert.match(r.detail, /^Key name: cli key; Scope: MCP; End date in 30 days; Computer: dev-box;.*Forwarded for \(not verified\): 203\.0\.113\.5$/);
    assert.equal(r.keyId, "");
  });
}

test("history: revoke, revoke-self, offboard, offboard-delete, reactivate", () => {
  assert.equal(one(ev({ action: "revoke", actor: "admin@example.com" })).action, "Key revoked");
  assert.equal(one(ev({ action: "revoke", actor: "admin@example.com" })).who, "admin@example.com");
  assert.equal(one(ev({ action: "revoke-self" })).action, "Key revoked by the key itself");
  assert.equal(one(ev({ action: "offboard", keyId: "", actor: "scim DELETE" })).action, "Person offboarded: their keys are limited");
  const d = one(ev({ action: "offboard-delete", actor: "scim DELETE" }));
  assert.equal(d.action, "Key deleted: its owner was offboarded");
  assert.equal(one(ev({ action: "reactivate", keyId: "", actor: CONSOLE })).action, "Person reactivated");
});
const CONSOLE = "ambit-console";

test("history: cleanup-delete says why, in the action and in who", () => {
  const a = one(ev({ action: "cleanup-delete", actor: CONSOLE, detail: "because=inactivity" }));
  assert.deepEqual([a.action, a.who, a.reason, a.detail], ["Key deleted: its owner did not sign in", "Ambit (automatic)", "the owner has not signed in within the inactivity limit", ""]);
  const b = one(ev({ action: "cleanup-delete", actor: CONSOLE, detail: "because=end-date" }));
  assert.deepEqual([b.action, b.reason], ["Key deleted: its end date passed", "the key's end date passed"]);
  const old = one(ev({ action: "cleanup-delete", actor: CONSOLE })); // written before the reason was recorded
  assert.deepEqual([old.action, old.reason], ["Key deleted: it had stopped", "the key had stopped"]);
});

test("history: the console's own actions show 'Ambit (automatic)' and the reason; a person's actions show no reason", () => {
  for (const code of ["repair", "repair-delete", "settings-changed", "refresh", "agent-stopped", "agent-orphan-stop"]) {
    const r = one(ev({ action: code, actor: CONSOLE, keyId: "" }));
    assert.equal(r.who, "Ambit (automatic)", code);
    assert.notEqual(r.reason, "", code);
  }
  assert.equal(one(ev({ action: "revoke" })).reason, "");
});

test("history: repair, repair-delete, refresh, exposed", () => {
  assert.equal(one(ev({ action: "repair", actor: CONSOLE })).action, "Key brought up to date");
  assert.equal(one(ev({ action: "repair-delete", actor: CONSOLE, detail: "unreadable" })).detail, "");
  assert.equal(one(ev({ action: "repair-delete", actor: CONSOLE })).action, "Key deleted by a repair: its owner is gone, offboarded or of another kind, or its record could not be read");
  const r = one(ev({ action: "refresh", keyId: "", detail: "keys=3" }));
  assert.deepEqual([r.action, r.detail], ["Keys refreshed at sign-in", "3 keys got the owner's new groups"]);
  assert.equal(one(ev({ action: "refresh", keyId: "", detail: "keys=1" })).detail, "1 key got the owner's new groups");
  const x = one(ev({ action: "exposed", actor: "scim DELETE", detail: "issuedBy=admin-b@example.com stops=2026-12-11T09:00:00Z" }));
  assert.deepEqual([x.action, x.detail], ["End date lowered: its issuer was offboarded", "Issued by admin-b@example.com; it now stops on 2026-12-11"]);
});

test("history: service account actions", () => {
  const c = one(ev({ action: "sa-create", keyId: "", email: "ci@svc.ambit.internal", detail: "group=eng-ci" }));
  assert.deepEqual([c.action, c.detail, c.owner], ["Service account created", "Group eng-ci", "ci@svc.ambit.internal"]);
  assert.equal(one(ev({ action: "sa-delete", keyId: "" })).action, "Service account deleted");
  assert.equal(one(ev({ action: "sa-delete-key" })).action, "Key deleted with its service account");
});

test("history: settings-changed lists only what changed since the older settings-changed event", () => {
  const rows = historyRows([
    ev({ at: "2026-12-03T00:00:00Z", action: "settings-changed", actor: CONSOLE, keyId: "", email: "", detail: settingsLine(14) }),
    ev({ at: "2026-12-02T00:00:00Z", action: "create" }),
    ev({ at: "2026-12-01T00:00:00Z", action: "settings-changed", actor: CONSOLE, keyId: "", email: "", detail: settingsLine(30) }),
  ], []);
  assert.deepEqual([rows[0].action, rows[0].detail], ["Settings changed", "Inactivity limit 30 days → 14 days"]);
  assert.match(rows[2].detail, /^Personal keys on; Inactivity limit 30 days;/);
});

test("history: agent actions, and an unknown action shows its code in words", () => {
  const a = one(ev({ action: "agent-update", keyId: "", detail: "agent=grok-bot changed=scope,ranges" }));
  assert.deepEqual([a.action, a.detail], ["Agent changed", "Agent grok-bot; changed: scope, ranges"]);
  assert.equal(one(ev({ action: "agent-orphaned", keyId: "", detail: "agent=grok-bot stops in 14 days unless an admin moves it" })).detail, "Agent grok-bot; stops in 14 days unless an admin moves it");
  assert.equal(one(ev({ action: "agent-stop" })).action, "Agent stopped");
  assert.equal(one(ev({ action: "agent-move", keyId: "", detail: "agent=grok-bot from=ana@example.com" })).detail, "Agent grok-bot; from ana@example.com");
  assert.equal(one(ev({ action: "oauth-client-delete", keyId: "", detail: "client=abc" })).detail, "Client abc");
  assert.equal(one(ev({ action: "new-thing-2027", keyId: "" })).action, "New thing 2027");
});

test("history: every action the console writes has words (no raw code reaches the page)", () => {
  const known = ["create", "revoke", "revoke-self", "offboard", "offboard-delete", "reactivate", "cleanup-delete", "repair", "repair-delete", "refresh", "settings-changed", "exposed",
    "sa-create", "sa-delete", "sa-delete-key", "admin-password-changed", "cli-signin-open", "cli-signin-confirm", "cli-signin-deny", "agent-create", "agent-update", "agent-move", "agent-delete",
    "agent-delete-key", "agent-repair-delete", "agent-stop", "agent-stop-key", "agent-stop-unlisted", "agent-stopped", "agent-stop-not-confirmed", "agent-start",
    "agent-orphaned", "agent-orphan-stop", "oauth-signing-key-rotation", "oauth-client-delete"];
  for (const c of known) assert.ok(actionCodes.includes(c), c);
  for (const c of known) assert.notEqual(one(ev({ action: c, keyId: "" })).action.toLowerCase(), c);
});

test("filterHistory: by action and by owner; pages of 50", () => {
  const rows = historyRows([ev({ action: "create" }), ev({ action: "revoke", email: "bob@example.com" }), ev({ action: "revoke", email: "ana@example.com" })], []);
  assert.equal(filterHistory(rows, { action: "revoke", owner: "" }).length, 2);
  assert.equal(filterHistory(rows, { action: "revoke", owner: "BOB" }).length, 1);
  assert.equal(filterHistory(rows, { action: "", owner: "ana" }).length, 1);
  assert.equal(filterHistory(rows, { action: "", owner: "" }).length, 3);
  const many = Array.from({ length: 120 }, (_, i) => i);
  assert.deepEqual([pageCount(0), pageCount(50), pageCount(51), pageCount(120)], [1, 1, 2, 3]);
  assert.deepEqual([pageOf(many, 0).length, pageOf(many, 2).length, pageOf(many, 2)[0]], [50, 20, 100]);
});

test("eventsOfKey: the key's own events and the command-line sign-in events of the request that made it", () => {
  const events = [
    ev({ action: "revoke", keyId: "kkkkkkkkkkkk" }),
    ev({ action: "cli-signin-confirm", keyId: "", detail: JSON.stringify({ via: "cli", request: "r1" }) }),
    ev({ action: "create", keyId: "kkkkkkkkkkkk", detail: JSON.stringify({ via: "cli", request: "r1" }) }),
    ev({ action: "cli-signin-open", keyId: "", detail: JSON.stringify({ via: "cli", request: "r1" }) }),
    ev({ action: "cli-signin-open", keyId: "", detail: JSON.stringify({ via: "cli", request: "r2" }) }),
    ev({ action: "create", keyId: "oooooooooooo" }),
  ];
  assert.deepEqual(eventsOfKey(events, "kkkkkkkkkkkk").map((e) => e.action), ["revoke", "cli-signin-confirm", "create", "cli-signin-open"]);
  assert.deepEqual(eventsOfKey(events, "oooooooooooo").map((e) => e.action), ["create"]);
  assert.deepEqual(eventsOfKey(events, "zzzzzzzzzzzz"), []);
});

test("a console test key has its own kind, so an admin can filter it out or look for it", () => {
  assert.equal(keyKind({ owner: "ana@example.com", consoleTest: "server/time" }), "console test");
  assert.equal(keyKind({ owner: "ana@example.com" }), "personal");
});
