# ntfy

Phone notifications through an [ntfy](https://ntfy.sh) topic, on ntfy.sh or your own server. Each
connection is one topic; a notification channel sends through it.

## Set it up

1. Install the ntfy app on your phone and subscribe to a topic.
2. On this page's **Settings** tab, fill in the **Server URL** (`https://ntfy.sh` by default) and the
   **Topic**. For a protected topic, add an access token (`ntfy token add`).
3. In **Notifications → New channel**, name it and pick this connection to send through.

:::warning
On ntfy.sh, anyone who knows a topic can read it. Pick a long random topic, or use an access token.
:::

:::note
The plugin reaches only the server URL you type in. The topic and token are sealed on the hub.
:::

More: [Notifications](https://github.com/gvart/hearth/blob/main/docs/notifications.md).
