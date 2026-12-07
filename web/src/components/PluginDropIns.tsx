import { useState } from 'react';
import { useReloadPluginRegistry, type PluginRegistry } from '../api/pluginregistry.ts';
import { docsURL } from '../docs.ts';
import { dropInState, type DropInState } from '../pluginregistry.ts';
import { TierBadge } from './PluginBits.tsx';
import type { OpenDialog } from './pluginDialog.ts';
import { Badge, Button, Card, DataTable, EmptyState } from './ui/index.tsx';

const states: Record<DropInState, { label: string; tone: 'accent' | 'ok' | 'warn' | 'danger' | 'neutral' }> = {
  new: { label: 'New: not enabled', tone: 'accent' },
  changed: { label: 'Changed on disk: stopped', tone: 'warn' },
  enabled: { label: 'Enabled', tone: 'ok' },
  refused: { label: 'Refused', tone: 'danger' },
  taken: { label: 'Name taken', tone: 'danger' },
};

/** Reload: ask the hub to scan plugins.d again, as `hearth plugin reload` does. */
export function ReloadButton() {
  const reload = useReloadPluginRegistry();
  const [busy, setBusy] = useState(false);
  return (
    <Button
      disabled={busy}
      onClick={() => {
        setBusy(true);
        void reload().finally(() => {
          setBusy(false);
        });
      }}
    >
      {busy ? 'Reloading…' : 'Reload'}
    </Button>
  );
}

/** Settings, Plugins, Drop-ins: the directories of <data-dir>/plugins.d, and what the hub does with each. */
export function DropInsTab({ reg, onDialog }: { reg: PluginRegistry; onDialog: OpenDialog }) {
  if (reg.dropins.length === 0) {
    return (
      <EmptyState title="No drop-ins found">
        A drop-in is a plugin you put on this hub’s disk yourself: a directory in <code>plugins.d</code> in the hub’s data
        directory, holding <code>hearth-plugin.yaml</code> and the module or program it names. Reload once it is there.
        It is the only way to run your own program as a plugin. <a href={docsURL('plugins.md')}>How to write one</a>
      </EmptyState>
    );
  }
  return (
    <>
      <div className="registry-note" role="note">
        Drop-ins are Custom: not reviewed by anyone. A WASM drop-in runs sandboxed; a program drop-in has no sandbox.
        Enabling one pins its files; if they change on disk, the plugin stops until you approve it again. Only the hub
        whose data directory holds it runs it.
      </div>
      <Card title="plugins.d" labelledBy="dropins-title">
        <DataTable className="network device-plugins registry-dropins" label="Drop-ins">
          <thead>
            <tr>
              <th>Drop-in</th>
              <th>Runs as</th>
              <th>State</th>
              <th />
            </tr>
          </thead>
          <tbody>
            {reg.dropins.map((d) => {
              const { state, reason } = dropInState(d, reg.installed);
              const s = states[state];
              const installed = reg.installed.find((p) => p.name === d.name && p.kind === 'dropin');
              const denied = reg.decisions.install === 'deny';
              return (
                <tr key={d.dir}>
                  <td className="registry-source-cell">
                    <span className="name">{d.name}</span>{' '}
                    {d.version ? <span className="muted small mono">{d.version}</span> : null} <TierBadge tier="custom" />
                    {d.description ? <div className="small registry-dropin-about">{d.description}</div> : null}
                    <div className="muted small mono" title={d.dir}>
                      plugins.d/{d.dir.split('/').pop()}
                    </div>
                    {/* The module's SHA-256, as Installed shows it; the digest of every file is on hover. */}
                    {d.program_sha256 ? (
                      <div
                        className="muted small"
                        title={`The module's SHA-256: ${d.program_sha256}${d.digest ? `\nDigest of every file: ${d.digest}` : ''}`}
                      >
                        module <span className="mono">{d.program_sha256.slice(0, 12)}</span>
                      </div>
                    ) : d.digest ? (
                      <div className="muted small" title={`Digest of every file: ${d.digest}`}>
                        files <span className="mono">{d.digest.slice(0, 12)}</span>
                      </div>
                    ) : null}
                  </td>
                  <td className="small">
                    {d.runtime === 'wasm' ? (
                      'WASM, sandboxed'
                    ) : d.runtime ? (
                      <>
                        A program, not sandboxed <Badge tone="danger">High access</Badge>
                      </>
                    ) : (
                      ''
                    )}
                  </td>
                  <td className="small">
                    <Badge tone={s.tone}>{s.label}</Badge>
                    {reason ? <div className="muted registry-why">{reason}</div> : null}
                  </td>
                  <td>
                    <div className="row-actions">
                      {state === 'new' ? (
                        <Button
                          variant="primary"
                          small
                          disabled={denied}
                          title={denied ? 'Policy denies installing plugins' : undefined}
                          onClick={() => {
                            onDialog({ kind: 'enable', dropin: d });
                          }}
                        >
                          Enable…
                        </Button>
                      ) : state === 'changed' && installed ? (
                        <Button
                          small
                          disabled={reg.decisions.update === 'deny'}
                          onClick={() => {
                            onDialog({ kind: 'update', plugin: installed, version: '' });
                          }}
                        >
                          Approve again…
                        </Button>
                      ) : null}
                    </div>
                  </td>
                </tr>
              );
            })}
          </tbody>
        </DataTable>
      </Card>
    </>
  );
}
