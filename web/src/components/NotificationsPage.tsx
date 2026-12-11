import { useState, useSyncExternalStore } from 'react';
import { useNotifyConfig, type MovedChannel, type NotifyChannelConfig } from '../api/admin.ts';
import type { NotifyChannel } from '../api/client.ts';
import { useNotifyChannels, useTestNotifyChannel } from '../api/hooks.ts';
import { usePluginViews } from '../api/pluginviews.ts';
import { channelTarget, connectPlatformHash } from '../nav.ts';
import { recordTest, subscribeTests, testResults, testWords } from '../notifytests.ts';
import { pluginLabel } from '../pluginui.ts';
import { ChannelDialog, DeleteChannelDialog } from './ChannelDialog.tsx';
import './PlatformsPage.css';
import { pluginProblem } from './pluginErrors.ts';
import { Alert, Banner, Button, ExpandableSection, PageHeader, StatusIndicator, Table, type TableColumn } from './ui/index.tsx';
import { buttonClass } from './ui/classes.ts';
import { flash } from './ui/flashes.ts';
import { toast } from './ui/toasts.ts';

/** The Connect platform wizard, opened on its notifier flow: plugin, connection and channel in one go. */
const addChannelHash = `${connectPlatformHash}?category=notify`;

/**
 * The hub's notification channels and their editor. Each row sends itself a test, and says how the
 * last one from this tab ended (the reason of a failure is a message at the top of the page); choose
 * a channel to edit or delete it.
 */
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
  const [chosen, setChosen] = useState<string[]>([]);
  const test = useTestNotifyChannel();
  const tested = useSyncExternalStore(subscribeTests, testResults);
  const list = channels.data ?? [];
  // One way to add a channel: on a connection there is, else through the wizard, which sets one up.
  const addOnConnection = editable && hasInstance;
  const sendTest = (name: string) => {
    test.mutate(name, {
      onSuccess: () => {
        recordTest(name, { ok: true, at: Date.now() });
        toast(`Test sent to ${name}.`);
      },
      onError: (err) => {
        const c = list.find((x) => x.name === name);
        const label = c?.plugin ? pluginLabel(views, c.plugin) : (c?.type ?? 'The notifier');
        const problem = pluginProblem(err.message, label);
        recordTest(name, { ok: false, at: Date.now(), reason: problem.title });
        flash({
          id: `notify-test-${name}`,
          scope: '#/notifications',
          type: 'error',
          header: `The test to ${name} was not sent`,
          content: (
            <>
              <p>{problem.title}</p>
              {problem.hint ? <p>{problem.hint}</p> : null}
              <ExpandableSection header="Show details">
                <pre className="mono small platform-popover-raw">{problem.details}</pre>
              </ExpandableSection>
            </>
          ),
        });
      },
    });
  };

  const columns: TableColumn<NotifyChannel>[] = [
    {
      id: 'name',
      header: 'Channel',
      sortingField: 'name',
      alwaysVisible: true,
      cell: (c) => <span className="name">{c.name}</span>,
    },
    {
      id: 'through',
      header: 'Sends through',
      sortingField: (c) => (c.plugin ? channelTarget(pluginLabel(views, c.plugin), c.instance) : c.type),
      cell: (c) => <span className="muted">{c.plugin ? channelTarget(pluginLabel(views, c.plugin), c.instance) : c.type}</span>,
    },
    {
      id: 'test',
      header: 'Last test',
      cell: (c) => {
        const r = tested[c.name];
        if (test.isPending && test.variables === c.name) {
          return <StatusIndicator type="in-progress">Sending</StatusIndicator>;
        }
        if (!r) {
          return <span className="muted">Not tested yet</span>;
        }
        return (
          <span title={r.reason}>
            <StatusIndicator type={r.ok ? 'success' : 'error'}>{testWords(r, Date.now())}</StatusIndicator>
          </span>
        );
      },
    },
    {
      id: 'actions',
      header: <span className="sr-only">Actions</span>,
      label: 'Actions',
      alwaysVisible: true,
      align: 'end',
      cell: (c) => (
        <Button
          small
          aria-label={`Send test to ${c.name}`}
          disabledReason={test.isPending ? 'Sending a test now' : undefined}
          onClick={() => {
            sendTest(c.name);
          }}
        >
          Send test
        </Button>
      ),
    },
  ];

  return (
    <main className="content">
      <PageHeader
        title="Notifications"
        info="notifications"
        description={
          <>
            Where Hearth tells you what happened. Automations send to a channel by name.
            {addOnConnection ? (
              <>
                {' '}
                <a href={addChannelHash}>Connect another notifier</a>
              </>
            ) : null}
          </>
        }
        actions={
          addOnConnection ? (
            <Button
              variant="primary"
              onClick={() => {
                setEditing('new');
              }}
            >
              Add channel
            </Button>
          ) : (
            <a className={buttonClass('primary')} href={addChannelHash}>
              Add channel
            </a>
          )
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
        selection="single"
        selected={chosen}
        onSelectionChange={setChosen}
        selectionActions={(rows) => {
          const c = rows[0];
          // Shown before a choice too, so the page says what can be done to a channel.
          if (!c) {
            const pick = 'Select a channel first.';
            return (
              <>
                <Button disabledReason={pick}>Delete</Button>
                <Button disabledReason={pick}>Edit</Button>
              </>
            );
          }
          const cfg = config.data?.channels.find((x) => x.name === c.name);
          const fileReason = 'This hub keeps its channels in a file: change them there.';
          return (
            <>
              <Button
                disabledReason={cfg ? undefined : fileReason}
                onClick={() => {
                  setDeleting(c.name);
                }}
              >
                Delete
              </Button>
              <Button
                disabledReason={cfg ? undefined : fileReason}
                onClick={() => {
                  if (cfg) {
                    setEditing(cfg);
                  }
                }}
              >
                Edit
              </Button>
            </>
          );
        }}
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
            setChosen([]);
          }}
        />
      ) : null}
    </main>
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
        <a href={addChannelHash}>Connect it</a>, then add the channel again with the same name. Their old
        settings were not kept.
      </Banner>
    </div>
  );
}
