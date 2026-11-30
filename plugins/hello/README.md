# Hello

The smallest official plugin, and the example of everything a plugin README can show. It reports
one device, **Hello**, whose `greeting` entity says hello to whoever you name in its settings.

![The Hello plugin: one device, one entity, one command](docs/hello.png)

Right now it says: :entity[greeting]{device=hello}

## Set it up

1. Open **Settings** on this page.
2. Type who to greet (the default is `world`) and save.
3. The **Hello** device shows on the Devices page within seconds.

:::tip
Change the name and watch the greeting above follow: entity values on this page are live.
:::

## Commands

| Command | Class | What it does |
| --- | --- | --- |
| `greet` | read | Says hello, and changes nothing |

:command[Say hello]{name=greet}

Every button here runs a command the plugin's manifest declares, through policy at the class the
manifest gives it, and is audited. A button for anything else is drawn off, like this one, which
names a command Hello does not have:

:command[Reboot the hub]{name=reboot}

## How it works

```mermaid
flowchart LR
  hub[Hearth hub] -- settings --> hello[hello.wasm]
  hello -- device and entity --> hub
  hub -- greet --> hello
```

:::note[No network]
Hello reaches nothing outside its sandbox: its manifest grants it no host.
:::

:::warning
A README never loads anything from the web. This remote image is shown as a link instead:
![a tracking pixel](https://example.com/pixel.gif)
:::

Write your own: [Build a plugin](https://github.com/gvart/hearth/blob/main/docs/plugin-guide.md).
