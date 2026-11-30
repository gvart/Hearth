import { useState } from 'react';
import {
  useAddPluginIndex,
  useRemovePluginIndex,
  type PluginIndex,
  type PluginRegistry,
} from '../api/pluginregistry.ts';
import { docsURL } from '../docs.ts';
import { checkIndexLocation, indexLabel, indexState, installedFrom, keysFromText } from '../pluginregistry.ts';
import { ConfirmDialog } from './ConfirmDialog.tsx';
import { changeError } from './pluginErrors.ts';
import { CustomNotice, TierBadge } from './PluginBits.tsx';
import type { OpenDialog } from './pluginDialog.ts';
import { Badge, Button, Card, DataTable, EmptyState } from './ui/index.tsx';

/** Settings, Plugins, Sources: the indexes the hub reads, the built-in ones and those an admin added. */
export function SourcesTab({ reg, onDialog }: { reg: PluginRegistry; onDialog: OpenDialog }) {
  const builtin = reg.indexes.some((ix) => ix.builtin);
  return (
    <>
      {!builtin ? (
        <div className="registry-note" role="note">
          <strong>The official and community catalogs are not available in this build yet.</strong> It carries no key
          to check them with, so the hub does not read them. Indexes you add below work as usual.
        </div>
      ) : null}
      {reg.indexes.length === 0 ? (
        <EmptyState
          title="No sources yet"
          action={
            <Button
              variant="primary"
              disabled={reg.decisions.index_add === 'deny'}
              onClick={() => {
                onDialog({ kind: 'addIndex' });
              }}
            >
              Add a custom index
            </Button>
          }
        >
          A source is an index: a signed list of plugins the hub can install. Add one you trust with its address and its
          public key. <a href={docsURL('plugins.md')}>How to publish one</a>
        </EmptyState>
      ) : (
        <Card title="Indexes" labelledBy="sources-title">
          <DataTable className="network device-plugins registry-sources" label="Plugin indexes">
            <thead>
              <tr>
                <th>Index</th>
                <th>State</th>
                <th>Serial</th>
                <th>Plugins</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {reg.indexes.map((ix) => (
                <SourceRow key={ix.id} index={ix} reg={reg} onDialog={onDialog} />
              ))}
            </tbody>
          </DataTable>
        </Card>
      )}
    </>
  );
}

function SourceRow({ index: ix, reg, onDialog }: { index: PluginIndex; reg: PluginRegistry; onDialog: OpenDialog }) {
  const from = installedFrom(ix, reg.installed);
  const state = indexState(ix);
  const why =
    from.length > 0
      ? `Needed by ${from.map((p) => p.name).join(', ')}: remove ${from.length === 1 ? 'it' : 'them'} first`
      : undefined;
  return (
    <tr>
      <td className="registry-source-cell">
        <TierBadge tier={ix.tier} /> <span className="name">{ix.builtin ? ix.name : ''}</span>
        <div className="mono small registry-url-full">{ix.url}</div>
        <div className="mono small registry-url-short" title={ix.url}>
          {indexLabel(ix.url)}
        </div>
        {ix.keys.length > 0 ? (
          <div className="muted small">
            Key{ix.keys.length > 1 ? 's' : ''}: <span className="mono">{ix.keys.join(', ')}</span>
          </div>
        ) : null}
      </td>
      <td className="small">
        {state === 'ok' ? (
          <Badge tone="ok">Current</Badge>
        ) : state === 'unpublished' ? (
          <>
            <Badge>Not published yet</Badge>
            <div className="muted">Nothing to read yet: its plugins show once its publisher publishes it.</div>
          </>
        ) : state === 'expired' ? (
          <>
            <Badge tone="warn">Expired</Badge>
            <div className="muted">No new installs or updates from it. Plugins already installed keep running.</div>
          </>
        ) : (
          <>
            <Badge tone="danger">Cannot be used</Badge>
            <div className="muted">{ix.error}</div>
          </>
        )}
      </td>
      <td className="small mono">{ix.serial ?? ''}</td>
      <td className="small">{state === 'unreadable' || state === 'unpublished' ? '' : ix.plugins}</td>
      <td>
        <div className="row-actions">
          {ix.builtin ? (
            <span className="muted small">Built in</span>
          ) : (
            <span title={why}>
              <Button
                variant="ghost"
                small
                disabled={from.length > 0 || reg.decisions.index_remove === 'deny'}
                aria-describedby={from.length > 0 ? `why-${ix.id}` : undefined}
                onClick={() => {
                  onDialog({ kind: 'removeIndex', index: ix });
                }}
              >
                Remove
              </Button>
              {why ? (
                <span id={`why-${ix.id}`} className="sr-only">
                  {why}
                </span>
              ) : null}
            </span>
          )}
        </div>
        {why ? <div className="muted small registry-why">{why}.</div> : null}
      </td>
    </tr>
  );
}

/** Adds an index an admin trusts: its address and the public keys that sign it. */
export function AddIndexDialog({ onClose }: { onClose: () => void }) {
  const add = useAddPluginIndex();
  const [url, setUrl] = useState('');
  const [keyText, setKeyText] = useState('');
  const [touched, setTouched] = useState(false);
  const problem = checkIndexLocation(url);
  const keys = keysFromText(keyText);
  return (
    <ConfirmDialog
      title="Add a custom index"
      actionClass="dangerous"
      confirmLabel="Add index"
      pendingLabel="Reading it…"
      pending={add.isPending}
      asksPassword
      confirmDisabled={problem !== undefined || keys.length === 0}
      error={add.isError ? changeError(add.error) : undefined}
      done={
        add.isSuccess
          ? `Added ${add.data.name}: it lists ${String(add.data.plugins)} plugin${add.data.plugins === 1 ? '' : 's'}, all of them Custom.`
          : undefined
      }
      onConfirm={() => {
        setTouched(true);
        if (problem === undefined && keys.length > 0) {
          add.mutate({ url: url.trim(), keys });
        }
      }}
      onClose={onClose}
    >
      <CustomNotice>
        Everything this index lists is Custom, reviewed by no one. The hub reads it now to check its signature with the
        keys you give, and refuses it if they do not match.
      </CustomNotice>
      <label className="field">
        Address
        <input
          type="text"
          className="mono"
          placeholder="https://plugins.example.com/index.json, or /srv/hearth/index.json"
          value={url}
          aria-invalid={touched && problem !== undefined ? 'true' : undefined}
          onChange={(e) => {
            setUrl(e.target.value);
          }}
        />
        {touched && problem ? <span className="error">{problem}</span> : null}
        <span className="muted small">
          An https address, or the absolute path of a file every hub can read.
        </span>
      </label>
      <label className="field">
        Public key
        <textarea
          className="mono"
          rows={2}
          placeholder="Base64 Ed25519 key, one per line"
          value={keyText}
          onChange={(e) => {
            setKeyText(e.target.value);
          }}
        />
        <span className="muted small">
          What <code>hearth plugin index keygen</code> printed for the publisher. The hub trusts the index only when one
          of these keys signed it.
        </span>
      </label>
    </ConfirmDialog>
  );
}

export function RemoveIndexDialog({ index, onClose }: { index: PluginIndex; onClose: () => void }) {
  const remove = useRemovePluginIndex();
  return (
    <ConfirmDialog
      title="Remove this index"
      actionClass="safe"
      confirmLabel="Remove"
      pendingLabel="Removing…"
      asksPassword
      pending={remove.isPending}
      error={remove.isError ? changeError(remove.error) : undefined}
      done={remove.isSuccess ? 'Removed. Nothing is read from it any more.' : undefined}
      onConfirm={() => {
        remove.mutate(index.id);
      }}
      onClose={onClose}
    >
      <p>
        The hub stops reading <span className="mono">{index.url}</span>. Add it again with its keys to use it later; the
        hub still remembers the newest serial it saw, so an older copy is refused.
      </p>
    </ConfirmDialog>
  );
}
