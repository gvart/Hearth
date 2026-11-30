// What the AI settings form and the Explain card decide, apart from the
// components so node --test can check it (web/test/ai.test.mjs).

/** The settings select's value for an instance: plugin/instance; '' is off. */
export function choiceKey(c: { plugin: string; instance: string }): string {
  return c.plugin === "" ? "" : `${c.plugin}/${c.instance}`;
}

/** The bounds ai.yaml keeps besides the instance: a save from the form leaves them as they are. */
export interface AIBounds {
  max_tokens: number;
  timeout_seconds: number;
  max_context_bytes: number;
}

/** The body of PUT /ai/config for the instance picked (a choiceKey), keeping the stored bounds. */
export function aiEditBody(pick: string, bounds: AIBounds, revision: string) {
  const i = pick.indexOf("/");
  if (pick === "" || i <= 0) {
    return { plugin: "", revision };
  }
  return {
    plugin: pick.slice(0, i),
    instance: pick.slice(i + 1),
    max_tokens: bounds.max_tokens,
    timeout_seconds: bounds.timeout_seconds,
    max_context_bytes: bounds.max_context_bytes,
    revision,
  };
}

/** Where an instance sends what it is asked, for a sentence: its hosts, or "nowhere yet". */
export function hostsText(hosts: string[]): string {
  return hosts.length > 0 ? hosts.join(", ") : "no host yet";
}

/** Who a question went to, as an answer says it: the instance, the model that answered, its hosts. */
export function aiWhere(s: {
  plugin: string;
  instance: string;
  model: string;
  hosts: string[];
}): string {
  let w = `${s.plugin}/${s.instance}`;
  if (s.model) {
    w += ` (${s.model})`;
  }
  return s.hosts.length > 0 ? `${w} at ${s.hosts.join(", ")}` : w;
}

/** The log sources typed into the Explain card: manager:name, one per line or comma, at most three. */
export function parseLogSources(text: string): {
  sources: string[];
  error: string;
} {
  const sources = [
    ...new Set(
      text
        .split(/[\n,]/)
        .map((s) => s.trim())
        .filter((s) => s !== ""),
    ),
  ];
  for (const s of sources) {
    const i = s.indexOf(":");
    if (i <= 0 || i === s.length - 1) {
      return {
        sources,
        error: `"${s}" is not manager:name, such as systemd:nginx.service`,
      };
    }
  }
  if (sources.length > 3) {
    return { sources, error: "At most three logs." };
  }
  return { sources, error: "" };
}

/** The browser remembers that its user saw a preview once: the first explanation shows one before sending. */
export const previewSeenKey = "hearth.ai.previewSeen";

/** What the editor says about a draft it just opened: who wrote it, and what is left to do. */
export function draftNotice(d: {
  model: string;
  attempts: number;
  valid: boolean;
  problems: unknown[];
}): string {
  const by = `Drafted by ${d.model}${d.attempts > 1 ? ` (${String(d.attempts)} tries)` : ""}. Nothing is saved yet.`;
  if (d.valid) {
    return `${by} Review every step, check the test result below, then Save.`;
  }
  const n = d.problems.length;
  return `${by} The hub does not accept it yet (${String(n)} problem${n === 1 ? "" : "s"}): fix ${n === 1 ? "it" : "them"} in the YAML view, or describe it again.`;
}
