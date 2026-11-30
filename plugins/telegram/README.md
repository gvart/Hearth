# Telegram

Phone notifications through a Telegram bot, to a chat, a group or a channel. Each connection is one
chat; a notification channel sends through it.

## Set it up

1. In Telegram, message [@BotFather](https://t.me/BotFather), send `/newbot`, and copy the token it
   gives you.
2. Send your bot a message (or add it to a group or channel), then read the chat's id from
   `https://api.telegram.org/bot<token>/getUpdates`.
3. On this page's **Settings** tab, fill in the **Bot token** and the **Chat id**, and save.
4. In **Notifications → New channel**, name it and pick this connection to send through.

:::note
The plugin reaches only `api.telegram.org`, or the self-hosted Bot API server you type in. The bot
token and chat id are sealed on the hub.
:::

More: [Notifications](https://github.com/gvart/hearth/blob/main/docs/notifications.md).
