// Starter templates: the empty Automations and Runbooks pages offer them, and each opens in its
// editor, filled in, for you to adjust and save. Nothing is saved by picking one. A template that
// needs to know something (which device, which channel) asks it once, before the editor opens,
// and every step that uses the answer gets it. Kept apart from the components so node --test can
// check them (web/test/templates.test.mjs).

import type { Device } from './api/client.ts';
import { plainService } from './runbooklabels.ts';

/** What a question is answered with: an enrolled device, a notification channel, or text. */
export type QuestionKind = 'device' | 'channel' | 'text';

export interface Question {
  /** The placeholder it fills: ${key} in the template. */
  key: string;
  label: string;
  kind: QuestionKind;
  hint?: string;
  /** What a text answer starts as. */
  initial?: string;
  /** A text answer filled in from the device another question picked: its hostname, then this. */
  fromDevice?: { question: string; suffix: string };
  /** A text answer offered from the device another question picked: what its agent may restart. */
  servicesOf?: string;
}

export interface Template {
  id: string;
  title: string;
  /** One line: what it does. */
  detail: string;
  /** What it needs before it can be saved or run, if anything. */
  needs?: string;
  /** It sends a notification, so it needs a channel to send it to. */
  needsChannel?: boolean;
  questions?: Question[];
  /** The file, with ${key} where an answer goes: as a whole value, or inside a "double-quoted" one. */
  yaml: string;
}

const channel: Question = {
  key: 'channel',
  label: 'Which channel should it notify?',
  kind: 'channel',
  hint: 'Where the notification goes: a channel sends through the ntfy or Telegram plugin.',
};

export const automationTemplates: Template[] = [
  {
    id: 'offline-alert',
    title: 'Tell me when a device goes offline',
    detail: 'A notification names the device, 30 s after it stops reporting.',
    needsChannel: true,
    questions: [channel],
    yaml: `id: offline-alert
description: Tell me when a device goes offline
triggers:
  - type: device
    to: offline        # leave out device: any device
actions:
  - type: notify
    channel: \${channel}
    title: "{{ .Trigger.Name }} is offline"
    message: "{{ .Trigger.Name }} stopped reporting at {{ .Trigger.Time }}"
`,
  },
  {
    id: 'restart-unhealthy',
    title: 'Restart a container when it stops answering',
    detail: 'Checks a health URL from the device, restarts the container after 30 s of failures.',
    needs: 'Checks and Restart services on in the device’s Capabilities',
    questions: [
      { key: 'device', label: 'Which device runs the container?', kind: 'device' },
      {
        key: 'container',
        label: 'Which container?',
        kind: 'text',
        hint: 'Its Docker name, such as jellyfin.',
        initial: 'jellyfin',
      },
      {
        key: 'url',
        label: 'Which URL tells it is healthy?',
        kind: 'text',
        hint: 'As the device sees it.',
        initial: 'http://127.0.0.1:8096/health',
      },
    ],
    yaml: `id: restart-unhealthy
description: Restart a container when its health check fails
triggers:
  - type: http
    url: \${url}   # as the device sees it
    from: \${device}                      # the device that runs the container
    for: 30s
actions:
  - type: restart
    device: \${device}
    service: "docker:\${container}"             # allow it in the device's Capabilities card
`,
  },
  {
    id: 'disk-almost-full',
    title: 'Warn me before a disk fills up',
    detail: 'A notification when a device’s disk stays above 90% for ten minutes.',
    needsChannel: true,
    questions: [{ key: 'device', label: 'Which device?', kind: 'device' }, channel],
    yaml: `id: disk-almost-full
description: Warn me before a disk fills up
triggers:
  - type: metric
    device: \${device}
    metric: disk
    above: 90
    for: 10m
actions:
  - type: notify
    channel: \${channel}
    title: "{{ .Trigger.Device }} disk is {{ printf \\"%.0f\\" .Trigger.Value }}% full"
    message: Time to clean up before it fills.
`,
  },
  {
    id: 'site-down',
    title: 'Tell me when a website stops answering',
    detail: 'Checks a URL from the hub every 10 s, and says why it failed.',
    needsChannel: true,
    questions: [
      {
        key: 'url',
        label: 'Which URL should answer?',
        kind: 'text',
        initial: 'http://grafana.lan:3000/api/health',
      },
      channel,
    ],
    yaml: `id: site-down
description: Tell me when a website stops answering
triggers:
  - type: http
    url: \${url}
    for: 1m
actions:
  - type: notify
    channel: \${channel}
    title: "{{ .Trigger.Target }} is down"
    message: "{{ .Trigger.Error }}"
`,
  },
];

export const runbookTemplates: Template[] = [
  {
    id: 'restart-and-verify',
    title: 'Restart a service and check it came back',
    detail: 'Asks before it acts, restarts a systemd unit, then checks its port.',
    needs: 'Restart services on in the device’s Capabilities',
    questions: [
      { key: 'device', label: 'Which device?', kind: 'device' },
      {
        key: 'service',
        label: 'Which service?',
        kind: 'text',
        hint: 'systemd:UNIT or docker:CONTAINER. The device must allow it in its Capabilities.',
        initial: 'systemd:pihole-FTL.service',
        servicesOf: 'device',
      },
      {
        key: 'address',
        label: 'Which address should answer once it is back?',
        kind: 'text',
        hint: 'host:port, checked from the hub.',
        fromDevice: { question: 'device', suffix: ':53' },
      },
    ],
    yaml: `id: restart-and-verify
description: Restart a service and check it came back
steps:
  - id: go-ahead
    type: prompt
    prompt: confirm
    message: "Restart \${service|plain} on \${device}?"
  - id: restart
    type: action
    action:
      type: restart
      device: \${device}
      service: \${service}   # allow it in the device's Capabilities card
  - id: answers
    type: check
    check:
      type: tcp
      address: \${address}
    within: 1m
    every: 5s
`,
  },
  {
    id: 'maintenance-window',
    title: 'Take a pause for maintenance',
    detail: 'A confirmation, a wait while you work, then a final go-ahead.',
    yaml: `id: maintenance-window
description: Pause for maintenance, with a check-in at each end
steps:
  - id: start
    type: prompt
    prompt: confirm
    message: Start the maintenance window?
  - id: work
    type: wait
    duration: 15m
  - id: done
    type: prompt
    prompt: confirm
    message: Is everything back up?
`,
  },
];

/** The template a link names, if any. */
export function templateOf(list: Template[], id: string): Template | undefined {
  return list.find((t) => t.id === id);
}

/** ${key}, or ${key|plain}: the answer as people read it ("pihole-FTL (systemd)" for systemd:pihole-FTL.service). */
const placeholder = /\$\{([a-z]+)(\|plain)?\}/g;

/** Text that YAML reads back as itself when written unquoted after "key: ". */
const plainSafe = /^[A-Za-z0-9_./][A-Za-z0-9_./:@-]*$/;

/** Whether the text before a point of a line leaves it inside a "double-quoted" value. */
function inQuotes(before: string): boolean {
  let open = false;
  for (let i = 0; i < before.length; i++) {
    const c = before[i];
    if (c === '\\' && open) {
      i++;
    } else if (c === '"') {
      open = !open;
    }
  }
  return open;
}

/**
 * The template's file with each ${key} replaced by its answer, written so that YAML reads back
 * exactly the answer whatever it holds (a quote, a #, a colon): escaped inside a quoted value,
 * and quoted when it stands alone and would not read back as itself. A question left
 * unanswered leaves an empty value, which the editor then asks for.
 */
export function fillTemplate(yaml: string, answers: Record<string, string>): string {
  return yaml
    .split('\n')
    .map((line) =>
      line.replace(placeholder, (_, key: string, plain: string | undefined, at: number) => {
        const given = (answers[key] ?? '').trim();
        const answer = plain ? plainService(given) : given;
        if (inQuotes(line.slice(0, at))) {
          return JSON.stringify(answer).slice(1, -1);
        }
        return plainSafe.test(answer) && !answer.endsWith(':') && !/^(true|false|null|yes|no|on|off|~|[\d.]+)$/i.test(answer)
          ? answer
          : JSON.stringify(answer);
      }),
    )
    .join('\n');
}

/** A service a device's agent may restart, as written: a pattern (systemd:*) is no suggestion. */
export function literalServices(d: Device | undefined): string[] {
  return (d?.facts.ceiling?.restart ?? []).filter((s) => !/[*?[\]]/.test(s));
}
