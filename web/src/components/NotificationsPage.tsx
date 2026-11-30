import { useState } from 'react';
import { useNotifyConfig, type MovedChannel, type NotifyChannelConfig } from '../api/admin.ts';
import type { NotifyChannel } from '../api/client.ts';
import { useNotifyChannels, useTestNotifyChannel } from '../api/hooks.ts';
import { usePluginViews } from '../api/pluginviews.ts';
import { channelTarget } from '../nav.ts';
import { pluginLabel } from '../pluginui.ts';
import { ChannelDialog, DeleteChannelDialog } from './ChannelDialog.tsx';
import { Banner, Button, PageHeader } from './ui/index.tsx';


/** The hub's notification channels, each with a test-send button, and their editor. */
export function NotificationsPage() {
  const channels = useNotifyChannels();
  // What the editor knows of each channel: which fields are set. Absent on a
  // hub that keeps its configuration in files.
  const config = useNotifyConfig();
  const editable = config.isSuccess;
  const [editing, setEditing] = useState<NotifyChannelConfig | 'new' | null>(null);
  const [deleting, setDeleting] = useState('');
  const list = channels.data ?? [];

  return (
    <main className="content">
      <PageHeader
        title="Notifications"
        description={
          channels.data
            ? list.length === 0
              ? 'Where Hearth tells you what happened: no channels yet'
              : `${String(list.length)} channel${list.length === 1 ? '' : 's'}`
            : undefined
        }
        actions={
          editable ? (
            <Button
              variant="primary"
              onClick={() => {
                setEditing('new');
              }}
            >
              New channel
            </Button>
          ) : undefined
        }
      />

      {config.data && config.data.moved.length > 0 ? <MovedBanner moved={config.data.moved} /> : null}

      {channels.isError ? (
        <div className="error-box" role="alert">
          Could not load channels: {channels.error.message}
        </div>
      ) : channels.isPending ? (
        <p className="muted">Loading channels…</p>
      ) : list.length === 0 ? (
        <div className="empty">
          <h2>Set up a channel</h2>
          <p className="muted">
            A channel sends through a notifier plugin&apos;s instance: an ntfy topic or a Telegram chat, set up on
            the plugin&apos;s page with its server and tokens. Add one here, or import <code>notify.yaml</code> with{' '}
            <code>hearth config import</code>. Automations send to channels by name with a <code>notify</code>{' '}
            action.
          </p>
        </div>
      ) : (
        <div className="table-wrap">
          <table className="devices kube">
            <thead>
              <tr>
                <th>Channel</th>
                <th>Sends through</th>
                <th aria-label="Actions" />
              </tr>
            </thead>
            <tbody>
              {list.map((c) => {
                const cfg = config.data?.channels.find((x) => x.name === c.name);
                return (
                  <ChannelRow
                    key={c.name}
                    channel={c}
                    onEdit={
                      cfg
                        ? () => {
                            setEditing(cfg);
                          }
                        : undefined
                    }
                    onDelete={
                      cfg
                        ? () => {
                            setDeleting(c.name);
                          }
                        : undefined
                    }
                  />
                );
              })}
            </tbody>
          </table>
        </div>
      )}
      {editing ? (
        <ChannelDialog
          channel={editing === 'new' ? undefined : editing}
          onClose={() => {
            setEditing(null);
          }}
        />
      ) : null}
      {deleting ? (
        <DeleteChannelDialog
          name={deleting}
          onClose={() => {
            setDeleting('');
          }}
        />
      ) : null}
    </main>
  );
}

function ChannelRow({
  channel,
  onEdit,
  onDelete,
}: {
  channel: NotifyChannel;
  onEdit?: () => void;
  onDelete?: () => void;
}) {
  const test = useTestNotifyChannel();
  const views = usePluginViews().data?.plugins ?? [];
  const target = channel.plugin ? channelTarget(pluginLabel(views, channel.plugin), channel.instance) : channel.type;

  return (
    <tr className="static">
      <td>
        <span className="name mono">{channel.name}</span>
      </td>
      <td className="muted">{target}</td>
      <td>
        <div className="notify-test">
          {test.isSuccess ? (
            <span className="pill pill-ok" role="status">
              Sent
            </span>
          ) : null}
          {test.isError ? (
            <span className="error" role="alert">
              {test.error.message}
            </span>
          ) : null}
          <button
          className="btn btn-ghost btn-small"
          type="button"
          disabled={test.isPending}
          onClick={() => {
            test.mutate(channel.name);
          }}
        >
            {test.isPending ? 'Sending…' : 'Send test'}
          </button>
          {onEdit ? (
            <button className="btn btn-ghost btn-small" type="button" onClick={onEdit}>
              Edit
            </button>
          ) : null}
          {onDelete ? (
            <button className="btn btn-ghost btn-small" type="button" onClick={onDelete}>
              Delete
            </button>
          ) : null}
        </div>
      </td>
    </tr>
  );
}

/**
 * The stored channels skipped because their type moved to an official plugin
 * (ntfy, Telegram were built in): they send nothing until added again, under
 * the same name, through an instance of that plugin.
 */
function MovedBanner({ moved }: { moved: MovedChannel[] }) {
  const views = usePluginViews().data?.plugins ?? [];
  const label = (plugin: string) => pluginLabel(views, plugin);
  const plugins = [...new Set(moved.map((m) => m.plugin))];
  return (
    <div className="device-banner">
      <Banner label="Channels to add again" tone="warn">
        {moved.length === 1 ? 'Channel ' : 'Channels '}
        {moved.map((m, i) => (
          <span key={m.channel}>
            {i > 0 ? ', ' : ''}
            <strong>{m.channel}</strong> ({label(m.plugin)})
          </span>
        ))}{' '}
        send nothing: {moved.length === 1 ? 'its type is' : 'their types are'} now the official{' '}
        {plugins.map(label).join(' and ')} plugin{plugins.length === 1 ? '' : 's'}. Set up an
        instance of it (Settings → Plugins), then <strong>New channel</strong> with the same name. Their old
        settings were not kept.
      </Banner>
    </div>
  );
}
