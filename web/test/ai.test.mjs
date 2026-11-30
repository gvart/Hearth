// The AI settings form, the Explain card's log field and automation drafts. Run with `npm test` in web/.

import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import {
  aiEditBody,
  aiWhere,
  choiceKey,
  draftNotice,
  hostsText,
  parseLogSources,
} from "../src/ai.ts";
import { readAutomation } from "../src/automations/model.ts";

const bounds = { max_tokens: 1024, timeout_seconds: 600, max_context_bytes: 0 };

test("turning AI off sends only the plugin", () => {
  assert.deepEqual(aiEditBody("", bounds, "r1"), {
    plugin: "",
    revision: "r1",
  });
  assert.deepEqual(aiEditBody("/x", bounds, "r1"), {
    plugin: "",
    revision: "r1",
  });
});

test("a pick names the instance and keeps the stored bounds", () => {
  assert.deepEqual(aiEditBody("openai/ollama", bounds, "r"), {
    plugin: "openai",
    instance: "ollama",
    max_tokens: 1024,
    timeout_seconds: 600,
    max_context_bytes: 0,
    revision: "r",
  });
  assert.equal(
    choiceKey({ plugin: "anthropic", instance: "claude" }),
    "anthropic/claude",
  );
  assert.equal(choiceKey({ plugin: "", instance: "" }), "");
});

test("who a question went to", () => {
  assert.equal(
    aiWhere({
      plugin: "openai",
      instance: "ollama",
      model: "llama3.2",
      hosts: ["127.0.0.1:11434"],
    }),
    "openai/ollama (llama3.2) at 127.0.0.1:11434",
  );
  assert.equal(
    aiWhere({ plugin: "anthropic", instance: "c", model: "", hosts: [] }),
    "anthropic/c",
  );
  assert.equal(hostsText([]), "no host yet");
});

test("log sources are manager:name, at most three", () => {
  assert.deepEqual(parseLogSources(""), { sources: [], error: "" });
  assert.deepEqual(parseLogSources("systemd:a, docker:b\nsystemd:a"), {
    sources: ["systemd:a", "docker:b"],
    error: "",
  });
  assert.match(parseLogSources("nginx").error, /manager:name/);
  assert.match(parseLogSources("systemd:").error, /manager:name/);
  assert.match(parseLogSources("a:1,a:2,a:3,a:4").error, /three/);
});

test("a draft says who wrote it and what is left to do", () => {
  const valid = draftNotice({
    model: "llama3.2",
    attempts: 1,
    valid: true,
    problems: [],
  });
  assert.match(
    valid,
    /^Drafted by llama3\.2\. Nothing is saved yet\. .*Save\.$/,
  );
  const fixed = draftNotice({
    model: "m",
    attempts: 2,
    valid: false,
    problems: [{}, {}],
  });
  assert.match(fixed, /\(2 tries\).*2 problems\): fix them/);
  assert.match(
    draftNotice({ model: "m", attempts: 2, valid: false, problems: [{}] }),
    /1 problem\): fix it/,
  );
});

test("the draft the model is shown opens in the visual editor", () => {
  // DraftExample in internal/ai/automation.go: the shape a draft takes.
  const go = readFileSync(
    new URL("../../internal/ai/automation.go", import.meta.url),
    "utf8",
  );
  const example = /const DraftExample = `([\s\S]*?)`/.exec(go)?.[1];
  assert.ok(example, "DraftExample found");
  const read = readAutomation(example);
  assert.equal(read.ok, true, JSON.stringify(read.problems));
});
