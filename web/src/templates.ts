// Starter templates: the empty Automations and Runbooks pages offer them, and each opens in its
// editor, filled in, for you to adjust and save. Nothing is saved by picking one. Kept apart from the
// components so node --test can check them (web/test/templates.test.mjs).

export interface Template {
  id: string;
  title: string;
  /** One line: what it does. */
  detail: string;
  /** What it needs before it can be saved or run, if anything. */
  needs?: string;
  yaml: string;
}

export const automationTemplates: Template[] = [
  {
    id: 'offline-alert',
    title: 'Tell me when a device goes offline',
    detail: 'A notification names the device, 30 s after it stops reporting.',
    needs: 'A notification channel',
    yaml: `id: offline-alert
description: Tell me when a device goes offline.
triggers:
  - type: device
    to: offline        # leave out device: any device
actions:
  - type: notify
    channel: phone     # a channel from Settings, Notifications
    title: "{{ .Trigger.Name }} is offline"
    message: "{{ .Trigger.Hostname }} stopped reporting at {{ .Trigger.At }}"
`,
  },
  {
    id: 'restart-unhealthy',
    title: 'Restart a container when it stops answering',
    detail: 'Checks a health URL from the device, restarts the container after 30 s of failures.',
    needs: 'Checks and Restart services on in the device’s Capabilities',
    yaml: `id: restart-unhealthy
description: Restart a container when its health check fails.
triggers:
  - type: http
    url: http://127.0.0.1:8096/health   # as the device sees it
    from: my-server                      # the device that runs the container
    for: 30s
actions:
  - type: restart
    device: my-server
    service: docker:jellyfin             # allow it in the device's Capabilities card
`,
  },
  {
    id: 'disk-almost-full',
    title: 'Warn me before a disk fills up',
    detail: 'A notification when a device’s disk stays above 90% for ten minutes.',
    needs: 'A notification channel',
    yaml: `id: disk-almost-full
description: Warn me before a disk fills up.
triggers:
  - type: metric
    device: my-server
    metric: disk
    above: 90
    for: 10m
actions:
  - type: notify
    channel: phone
    title: "{{ .Trigger.Device }} disk is {{ printf \\"%.0f\\" .Trigger.Value }}% full"
    message: Time to clean up before it fills.
`,
  },
  {
    id: 'site-down',
    title: 'Tell me when a website stops answering',
    detail: 'Checks a URL from the hub every 10 s, and says why it failed.',
    needs: 'A notification channel',
    yaml: `id: site-down
description: Tell me when a website stops answering.
triggers:
  - type: http
    url: http://grafana.lan:3000/api/health
    for: 1m
actions:
  - type: notify
    channel: phone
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
    yaml: `id: restart-and-verify
description: Restart a service and check it came back.
steps:
  - id: go-ahead
    type: prompt
    prompt: confirm
    message: Restart pihole-FTL on my-server?
  - id: restart
    type: action
    action:
      type: restart
      device: my-server
      service: systemd:pihole-FTL.service   # allow it in the device's Capabilities card
  - id: answers
    type: check
    check: {type: tcp, address: my-server.lan:53}
    within: 1m
    every: 5s
`,
  },
  {
    id: 'maintenance-window',
    title: 'Take a pause for maintenance',
    detail: 'A confirmation, a wait while you work, then a final go-ahead.',
    yaml: `id: maintenance-window
description: Pause for maintenance, with a check-in at each end.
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
