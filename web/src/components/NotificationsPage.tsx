import { useState } from 'react';
import { useNotifyConfig, type MovedChannel, type NotifyChannelConfig } from '../api/admin.ts';
import type { NotifyChannel } from '../api/client.ts';
import { useNotifyChannels, useTestNotifyChannel } from '../api/hooks.ts';
import { usePluginViews } from '../api/pluginviews.ts';
import { channelTarget, connectPlatformHash } from '../nav.ts';
import { pluginLabel } from '../pluginui.ts';
import { ChannelDialog, DeleteChannelDialog } from './ChannelDialog.tsx';
import { Alert, Banner, Button, PageHeader, StatusIndicator, Table, type TableColumn } from './ui/index.tsx';
import { buttonClass } from './ui/classes.ts';

/** The Connect platform wizard, opened on its notifier flow: plugin, instance and channel in one go. */
const addChannelHash = `${connectPlatformHash}?category=notify`;

/** The hub's notification channels, each with a test-send button, and their editor. */
export function NotificationsPage() {
  const channels = useNotifyChannels();
  // What the editor knows of each channel: which fields are set. Absent on a
  // hub that keeps its configuration in files.
  const config = useNotifyConfig();
  const views = usePluginViews().data?.plugins ?? [];
  const editable = config.isSuccess;
  const hasInstance = (config.data?.notifiers ?? []).some((n) => n.instances.length > 0);
  const [editing, setEditing] = useState<NotifyChannelConfig | 'new' | null>(null);
  const [deleting, setDeleting] = useState('');
  const list = channels.data ?? [];

  const columns: TableColumn<NotifyChannel>[] = [
    {
      id: 'name',
      header: 'Channel',
      sortingField: 'name',
      alwaysVisible: true,
      cell: (c) => <span className="name mono">{c.name}</span>,
    },
    {
      id: 'through',
      header: 'Sends through',
      sortingField: (c) => (c.plugin ? channelTarget(pluginLabel(views, c.plugin), c.instance) : c.type),
      cell: (c) => <span className="muted">{c.plugin ? channelTarget(pluginLabel(views, c.plugin), c.instance) : c.type}</span>,
    },
    {
      id: 'actions',
      header: <span className="sr-only">Actions</span>,
      label: 'Actions',
      alwaysVisible: true,
      align: 'end',
      cell: (c) => {
        const cfg = config.data?.channels.find((x) => x.name === c.name);
        return (
          <ChannelActions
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
      },
    },
  ];

  return (
    <main className="content">
      <PageHeader
        title="Notifications"
        info="notifications"
        description="Where Hearth tells you what happened. Automations send to a channel by name."
        actions={
          <a className={buttonClass('primary')} href={addChannelHash}>
            Add channel
          </a>
        }
      />

      {config.data && config.data.moved.length > 0 ? <MovedBanner moved={config.data.moved} /> : null}

      <Table
        label="Channels"
        items={list}
        columns={columns}
        rowKey={(c) => c.name}
        filterText={(c) => `${c.name} ${c.plugin ?? c.type} ${c.instance ?? ''}`}
        filterPlaceholder="Find a channel"
        defaultSort={{ id: 'name', desc: false }}
        preferencesKey="notify-channels"
        loading={channels.isPending}
        error={
          channels.isError ? (
            <Alert
              type="error"
              header="Could not load channels"
              action={
                <Button
                  onClick={() => {
                    void channels.refetch();
                  }}
                >
                  Retry
                </Button>
              }
            >
              {channels.error.message}
            </Alert>
          ) : undefined
        }
        empty={
          <>
            <p>
              <strong>No channel yet</strong>
            </p>
            <p className="muted">
              A channel sends to your phone or a chat, through ntfy, Telegram or another notifier plugin. Until you add
              one, automations and approvals cannot reach you.
            </p>
            <a className={buttonClass('secondary')} href={addChannelHash}>
              Set up notifications
            </a>
          </>
        }
        actions={
          editable && hasInstance ? (
            <Button
              onClick={() => {
                setEditing('new');
              }}
            >
              New channel on an instance
            </Button>
          ) : undefined
        }
      />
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

function ChannelActions({
  channel,
  onEdit,
  onDelete,
}: {
  channel: NotifyChannel;
  onEdit?: () => void;
  onDelete?: () => void;
}) {
  const test = useTestNotifyChannel();
  return (
    <div className="notify-test">
      {test.isSuccess ? <StatusIndicator type="success">Sent</StatusIndicator> : null}
      {test.isError ? <StatusIndicator type="error">{test.error.message}</StatusIndicator> : null}
      <Button
        small
        disabled={test.isPending}
        aria-label={`Send a test to ${channel.name}`}
        onClick={() => {
          test.mutate(channel.name);
        }}
      >
        {test.isPending ? 'Sending…' : 'Send test'}
      </Button>
      {onEdit ? (
        <Button small aria-label={`Edit ${channel.name}`} onClick={onEdit}>
          Edit
        </Button>
      ) : null}
      {onDelete ? (
        <Button small aria-label={`Delete ${channel.name}`} onClick={onDelete}>
          Delete
        </Button>
      ) : null}
    </div>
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
        {plugins.map(label).join(' and ')} plugin{plugins.length === 1 ? '' : 's'}.{' '}
        <a href={addChannelHash}>Set up an instance of it</a>, then add the channel again with the same name. Their old
        settings were not kept.
      </Banner>
    </div>
  );
}
