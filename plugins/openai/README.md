# OpenAI-compatible

A language model for Hearth's AI features (explain a device, draft an automation, turn a recorded
terminal session into a runbook), through any OpenAI-compatible API: Ollama, LM Studio, vLLM,
OpenRouter or OpenAI itself. Each connection is one server and model.

## Set it up

1. On this page's **Settings** tab, fill in the **API address**, up to and with `/v1`, such as
   `http://127.0.0.1:11434/v1` for Ollama, and the **Model** as the server names it (`llama3.2`).
2. Add an **API key** if the server needs one; a local server usually does not.
3. In **Settings → AI**, pick this connection. AI stays off until you do.

:::note
The plugin reaches only the API address you type in. The hub builds the prompt and redacts
credentials before the plugin sees it; the plugin sends it and returns the answer, and never runs
anything.
:::

:::tip
A model on this host (Ollama, LM Studio) keeps everything on your network. Use **Preview what is
sent** to see the redacted prompt first.
:::

## How it works

```mermaid
flowchart LR
  hub[Hearth hub] -- redacted prompt --> llm[openai.wasm]
  llm -- one API call --> server[(Model server)]
  llm -- answer --> hub
```

More: [AI](https://github.com/gvart/hearth/blob/main/docs/ai.md).
