import { useState } from "react";
import { aiEditBody, choiceKey, hostsText } from "../ai.ts";
import { useAIConfig, useSaveAIConfig, type AIConfig } from "../api/ai.ts";
import { ApiError } from "../api/client.ts";
import { problemsOf } from "../api/admin.ts";
import { connectPlatformHash } from "../nav.ts";
import { pluginPageHash } from "../pluginui.ts";
import { ProblemList } from "./SettingsPage.tsx";
import { Banner } from "./ui/index.tsx";

/** The llm plugin instance the hub asks, as `hearth ai set` sets it: saving asks for the password again. */
export function AISettingsCard() {
  const config = useAIConfig();
  if (config.isPending) {
    return <p className="muted small">Loading…</p>;
  }
  if (config.isError) {
    return (
      <p className="error" role="alert">
        Could not load the AI settings: {config.error.message}
      </p>
    );
  }
  if (config.data === null) {
    return (
      <section className="panel-card">
        <h2>Model</h2>
        <p className="muted small">
          This hub keeps its configuration in files. Write <code>ai.yaml</code>{" "}
          and load it with <code>hearth config import</code> on the hub host.
        </p>
      </section>
    );
  }
  return <AIForm key={config.data.revision} stored={config.data} />;
}

function AIForm({ stored }: { stored: AIConfig }) {
  const [pick, setPick] = useState(() => choiceKey(stored));
  const save = useSaveAIConfig();
  const problems = save.error instanceof ApiError ? problemsOf(save.error) : [];
  const chosen = stored.choices.find((c) => choiceKey(c) === pick);
  // The stored instance, gone: still listed so the form shows what is saved.
  const missing = stored.missing && pick === choiceKey(stored);

  return (
    <section className="panel-card" aria-labelledby="ai-model-title">
      <h2 id="ai-model-title">Model</h2>
      {stored.legacy ? (
        <Banner label="AI settings to set up again" tone="warn">
          AI is off: the stored <code>ai.yaml</code> names a provider, and the
          providers are now the official <strong>openai</strong> (any
          OpenAI-compatible server: Ollama, LM Studio, OpenRouter) and{" "}
          <strong>anthropic</strong> plugins.{" "}
          <a href={connectPlatformHash}>Set up an instance</a> with its model
          and key, then pick it here and save: the save replaces the old
          ai.yaml, dropping the API key it still holds (sealed). Its settings
          are not carried over.
        </Banner>
      ) : null}
      <p className="muted small">
        {stored.enabled && !stored.missing ? (
          <>
            On:{" "}
            <span className="mono">
              {stored.plugin}/{stored.instance}
            </span>
            , which sends to{" "}
            <span className="mono">{hostsText(stored.hosts)}</span>.
          </>
        ) : stored.enabled ? null : (
          "Off. Hearth works fully without it."
        )}{" "}
        The model, its address and its key are the instance&apos;s settings, on
        its plugin page.
      </p>
      {stored.missing ? (
        <p className="error" role="alert">
          <span className="mono">
            {stored.plugin}/{stored.instance}
          </span>{" "}
          is not set up: AI answers nothing until it is again, or another
          instance is picked.
        </p>
      ) : null}
      {stored.choices.length === 0 ? (
        <p className="muted small">
          No llm plugin instance is set up.{" "}
          <a href={connectPlatformHash}>Connect a platform</a>:
          OpenAI-compatible (a local Ollama keeps everything in your lab) or
          Anthropic.
        </p>
      ) : null}
      <form
        className="form"
        onSubmit={(e) => {
          e.preventDefault();
          save.mutate(aiEditBody(pick, stored, stored.revision));
        }}
      >
        <label className="field">
          Instance
          <select
            value={pick}
            onChange={(e) => {
              save.reset();
              setPick(e.target.value);
            }}
          >
            <option value="">Off</option>
            {stored.choices.map((c) => (
              <option key={choiceKey(c)} value={choiceKey(c)}>
                {c.plugin}/{c.instance} ({hostsText(c.hosts)})
              </option>
            ))}
            {missing ? (
              <option value={choiceKey(stored)}>
                {choiceKey(stored)} (not set up)
              </option>
            ) : null}
          </select>
        </label>
        {chosen ? (
          <p className="muted small">
            What a question sends, redacted, goes to{" "}
            <span className="mono">{hostsText(chosen.hosts)}</span>.{" "}
            <a href={pluginPageHash(chosen.plugin, chosen.instance)}>
              Its settings
            </a>
          </p>
        ) : null}
        {problems.length > 0 ? (
          <ProblemList problems={problems} />
        ) : save.isError ? (
          <p className="error" role="alert">
            {save.error.message}
          </p>
        ) : null}
        {save.isSuccess ? (
          <p className="pill pill-ok" role="status">
            Saved
          </p>
        ) : null}
        <div className="settings-actions">
          <button
            className="btn btn-primary"
            type="submit"
            disabled={save.isPending || missing}
          >
            {save.isPending ? "Saving…" : "Save"}
          </button>
        </div>
      </form>
    </section>
  );
}
