// The words of one budget limit, on the Budgets page and on the page of a person.
import { test } from "node:test";
import assert from "node:assert/strict";
import { limitTitle, limitText, personBudgetsNote, useText } from "../src/lib/budgets.ts";

const limit = (window, kind, per, cap) => ({ window, kind, per, limit: cap, used: null, percent: null, resetsAt: "2026-12-28T00:00:00Z" });

test("limitTitle: who the limit is for, what it counts and in which window", () => {
  assert.equal(limitTitle(limit("month", "dollars", "group", 5000)), "Whole group, dollars this month");
  assert.equal(limitTitle(limit("week", "dollars", "person", 50)), "Each person, dollars this week: $50");
  assert.equal(limitTitle(limit("day", "requests", "person", 200)), "Each person, requests today: 200");
  assert.equal(limitTitle(limit("minute", "requests", "group", 9)), "Whole group, requests this minute");
});

test("limitText: a cap is written as it was set", () => {
  assert.equal(limitText(limit("week", "dollars", "group", 9)), "Limit $9");
  assert.equal(limitText(limit("week", "dollars", "group", 1.5)), "Limit $1.50");
  assert.equal(limitText(limit("week", "dollars", "group", 1.23456)), "Limit $1.23456");
  assert.equal(limitText(limit("day", "requests", "group", 500)), "Limit 500 requests");
});

test("useText: what is used of the limit, with a small spend not read as $0.00", () => {
  assert.equal(useText(limit("week", "dollars", "person", 50), 41), "$41.00 of $50 (estimated)");
  assert.equal(useText(limit("week", "dollars", "person", 50), 0.00003), "$0.00003 of $50 (estimated)");
  assert.equal(useText(limit("day", "requests", "person", 5), 0), "0 of 5 requests");
});

test("personBudgetsNote: without the counts the page does not say that no budget counts the person", () => {
  assert.equal(personBudgetsNote(false, 0), "No budget counts this person.");
  assert.equal(personBudgetsNote(false, 2), "");
  const unknown = "The counts are not known now (the counter store did not answer), so a budget of another group can be missing here.";
  assert.equal(personBudgetsNote(true, 0), unknown);
  assert.equal(personBudgetsNote(true, 2), unknown);
});
