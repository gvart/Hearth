import { useState } from "react";
import { aiEditBody, choiceKey, hostsText } from "../ai.ts";
import { useAIConfig, useSaveAIConfig, type AIConfig } from "../api/ai.ts";
import { ApiError } from "../api/client.ts";
import { problemsOf } from "../api/admin.ts";
import { connectHash } from "../connect.ts";
import { usePluginViews } from "../api/pluginviews.ts";
import { connectPlatformHash, navPage } from "../nav.ts";
import { pluginPageHash } from "../pluginui.ts";
import { ProblemList } from "./SettingsPage.tsx";
import { Alert, Banner, Button, EmptyState, Form, FormField, StatusIndicator } from "./ui/index.tsx";
import { useLeaveGuard } from "./ui/useLeaveGuard.tsx";

/** The llm plugin instance the hub asks, as `hearth ai set` sets it: saving asks for the password again. */
export function AISettingsCard() {
  const config = useAIConfig();
  if (config.isPending) {
    return <p className="muted small">Loading…</p>;
  }
  if (config.isError) {
    return (
      <Alert type="error" header="Could not load the AI settings">
        {config.error.message}
      </Alert>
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

/** Settings, AI: where the Connect wizard comes back to once a model plugin is set up. */
const aiSettingsHash = navPage("ai").hash;

function AIForm({ stored }: { stored: AIConfig }) {
  const [pick, setPick] = useState(() => choiceKey(stored));
  // What the hub holds now: the stored pick, or the one just saved (until the reload brings it).
  const [savedPick, setSavedPick] = useState(() => choiceKey(stored));
  const save = useSaveAIConfig();
  const dirty = pick !== savedPick;
  const leaveGuard = useLeaveGuard(dirty, () => undefined, false);
  const problems = save.error instanceof ApiError ? problemsOf(save.error) : [];
  const chosen = stored.choices.find((c) => choiceKey(c) === pick);
  // The stored instance, gone: still listed so the form shows what is saved.
  const missing = stored.missing && pick === choiceKey(stored);
  // A model plugin installed opens its page; one not installed yet opens the Connect wizard (its AI
  // group), which installs it and comes back here, not a page that says "No such plugin".
  const installed = usePluginViews().data?.plugins;
  const setUpHref = (plugin: string) =>
    installed?.some((p) => p.name === plugin)
      ? pluginPageHash(plugin)
      : connectHash({ back: aiSettingsHash });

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
        <Alert type="error" header="The chosen instance is not set up">
          <span className="mono">
            {stored.plugin}/{stored.instance}
          </span>{" "}
          is gone: AI answers nothing until it is set up again, or another
          instance is picked.
        </Alert>
      ) : null}
      {stored.choices.length === 0 ? (
        <EmptyState title="No model is set up">
          AI needs an instance of a model plugin. Set up{" "}
          <a href={setUpHref("openai")}>OpenAI-compatible</a> (a local
          Ollama keeps everything in your lab) or{" "}
          <a href={setUpHref("anthropic")}>Anthropic</a>, then pick it
          here.
        </EmptyState>
      ) : null}
      <Form
        label="AI model"
        error={problems.length > 0 ? <ProblemList problems={problems} /> : save.isError ? save.error.message : undefined}
        onSubmit={() => {
          save.mutate(aiEditBody(pick, stored, stored.revision), {
            onSuccess: () => {
              setSavedPick(pick);
            },
          });
        }}
        actions={
          <Button
            variant="primary"
            type="submit"
            disabled={save.isPending}
            disabledReason={
              missing
                ? "That instance is not set up: pick another, or Off."
                : // A legacy ai.yaml is replaced by any save, even of the pick shown.
                  !dirty && !stored.legacy
                  ? "Nothing to save: pick another instance, or Off."
                  : undefined
            }
          >
            {save.isPending ? "Saving…" : "Save"}
          </Button>
        }
      >
        <FormField
          label="Instance"
          constraintText="Off by default. Saving asks for your password again."
        >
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
        </FormField>
        {chosen ? (
          <p className="muted small">
            What a question sends, redacted, goes to{" "}
            <span className="mono">{hostsText(chosen.hosts)}</span>.{" "}
            <a href={pluginPageHash(chosen.plugin, chosen.instance)}>
              Its settings
            </a>
          </p>
        ) : null}
        {save.isSuccess ? (
          <StatusIndicator type="success">Saved</StatusIndicator>
        ) : null}
      </Form>
      {leaveGuard}
    </section>
  );
}
