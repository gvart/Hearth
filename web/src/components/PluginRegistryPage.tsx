import { useState } from 'react';
import { usePluginRegistry, type PluginRegistry } from '../api/pluginregistry.ts';
import type { PluginTab } from '../nav.ts';
import { BrowseTab } from './PluginBrowse.tsx';
import { PluginChangeDialog } from './PluginChangeDialog.tsx';
import { DropInsTab, ReloadButton } from './PluginDropIns.tsx';
import { GithubDialog } from './PluginGithubDialog.tsx';
import { InstalledTab, PluginDetails, RemoveDialog } from './PluginInstalled.tsx';
import { AddIndexDialog, RemoveIndexDialog, SourcesTab } from './PluginSources.tsx';
import { PluginTabs } from './PluginTabs.tsx';
import type { PluginDialog } from './pluginDialog.ts';
import { Tip } from './Tip.tsx';
import { Button, PageHeader } from './ui/index.tsx';
import './PanelsPage.css';
import './SettingsPage.css';
import './DevicePluginsPage.css';

/**
 * Settings → Plugins: the WASM plugins the hub runs, and where they come from. Installed, Browse what the
 * indexes offer, the Sources (indexes) the hub reads, and the Drop-ins on its own disk. Every install shows
 * what the plugin may do first, and asks for the password again.
 */
export function PluginRegistryPage({ tab }: { tab: PluginTab }) {
  const q = usePluginRegistry();
  const [dialog, setDialog] = useState<PluginDialog>();
  const close = () => {
    setDialog(undefined);
  };
  const reg = q.data;
  return (
    <main className="content">
      <PageHeader
        title={
          <>
            Plugins <Tip id="plugins" />
          </>
        }
        description="What teaches the hub new kinds of device. Each says who vouches for it, and what it may reach."
        actions={
          tab === 'dropins' ? (
            <ReloadButton />
          ) : tab === 'sources' ? (
            <Button
              variant="primary"
              disabled={reg?.decisions.index_add === 'deny'}
              onClick={() => {
                setDialog({ kind: 'addIndex' });
              }}
            >
              Add a custom index
            </Button>
          ) : (
            <Button
              disabled={reg?.decisions.install === 'deny'}
              onClick={() => {
                setDialog({ kind: 'github' });
              }}
            >
              Install from GitHub
            </Button>
          )
        }
      />
      <PluginTabs current={tab} />
      <div className="settings">
        {q.isError ? (
          <div className="error-box" role="alert">
            Could not load the plugins: {q.error.message}
          </div>
        ) : !reg ? (
          <p className="muted small">Loading…</p>
        ) : tab === 'browse' ? (
          <BrowseTab reg={reg} onDialog={setDialog} />
        ) : tab === 'sources' ? (
          <SourcesTab reg={reg} onDialog={setDialog} />
        ) : tab === 'dropins' ? (
          <DropInsTab reg={reg} onDialog={setDialog} />
        ) : (
          <InstalledTab reg={reg} onDialog={setDialog} />
        )}
      </div>
      {dialog && reg ? <Dialogs dialog={dialog} reg={reg} onDialog={setDialog} onClose={close} /> : null}
    </main>
  );
}

function Dialogs({
  dialog,
  reg,
  onDialog,
  onClose,
}: {
  dialog: PluginDialog;
  reg: PluginRegistry;
  onDialog: (d: PluginDialog | undefined) => void;
  onClose: () => void;
}) {
  switch (dialog.kind) {
    case 'install':
      return (
        <PluginChangeDialog
          mode="install"
          name={dialog.entry.name}
          label={dialog.entry.label}
          source={{ index: dialog.entry.index }}
          versions={dialog.entry.versions ?? [dialog.entry.version]}
          version={dialog.entry.version}
          indexHosts={dialog.entry.http_allow}
          onClose={onClose}
        />
      );
    case 'github':
      return (
        <GithubDialog
          onReview={(repo) => {
            onDialog({ kind: 'repo', repo });
          }}
          onClose={onClose}
        />
      );
    case 'repo':
      return <PluginChangeDialog mode="install" name="" source={{ repo: dialog.repo }} versions={[]} version="" indexHosts={[]} onClose={onClose} />;
    case 'enable':
      return (
        <PluginChangeDialog
          mode="install"
          name={dialog.dropin.name}
          source={{ dropin: true }}
          versions={[]}
          version=""
          indexHosts={[]}
          onClose={onClose}
        />
      );
    case 'update':
      return (
        <PluginChangeDialog
          mode="update"
          name={dialog.plugin.name}
          versions={dialog.available?.versions ?? (dialog.version === '' ? [] : [dialog.version])}
          version={dialog.version}
          installed={dialog.plugin}
          indexHosts={dialog.plugin.index_http_allow}
          onClose={onClose}
        />
      );
    case 'settings':
      return (
        <PluginChangeDialog
          mode="settings"
          name={dialog.plugin.name}
          versions={[dialog.plugin.version]}
          version={dialog.plugin.version}
          installed={dialog.plugin}
          indexHosts={dialog.plugin.index_http_allow}
          onClose={onClose}
        />
      );
    case 'details':
      return <PluginDetails plugin={dialog.plugin} reg={reg} onDialog={onDialog} onClose={onClose} />;
    case 'remove':
      return <RemoveDialog plugin={dialog.plugin} onClose={onClose} />;
    case 'addIndex':
      return <AddIndexDialog onClose={onClose} />;
    case 'removeIndex':
      return <RemoveIndexDialog index={dialog.index} onClose={onClose} />;
  }
}
