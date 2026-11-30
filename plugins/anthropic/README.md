# Anthropic

A language model for Hearth's AI features (explain a device, draft an automation, turn a recorded
terminal session into a runbook), through Anthropic's Messages API (Claude). Each connection is one
API key and model.

## Set it up

1. Create an API key at [console.anthropic.com](https://console.anthropic.com).
2. On this page's **Settings** tab, paste the **API key**. Leave **Model** empty for the default, or
   name another model id.
3. In **Settings → AI**, pick this connection. AI stays off until you do.

:::note
The plugin reaches only `api.anthropic.com`, or the API address you type in for a proxy. The hub
builds the prompt and redacts credentials before the plugin sees it; the plugin sends it and returns
the answer, and never runs anything. The API key is sealed on the hub.
:::

:::tip
Use **Preview what is sent** to see the redacted prompt before the first question leaves your
network.
:::

## How it works

```mermaid
flowchart LR
  hub[Hearth hub] -- redacted prompt --> llm[anthropic.wasm]
  llm -- Messages API --> api[(Anthropic)]
  llm -- answer --> hub
```

More: [AI](https://github.com/gvart/hearth/blob/main/docs/ai.md).
