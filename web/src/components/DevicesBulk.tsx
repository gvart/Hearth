// The actions of the Devices table on the rows chosen. Each runs the calls the device page has,
// one per device (upgrade) or one save (panel), so every upgrade is decided by policy and audited
// on its own, and the password is asked for as it is there.

import { useRef, useState } from 'react';
import { ApiError, type Device } from '../api/client.ts';
import { usePanels, useSavePanel } from '../api/hooks.ts';
import { useWithReauth } from '../api/reauth.ts';
import { upgradeApi } from '../api/upgrade.ts';
import { remainingIds, stopsBulkRun, upgradeTargets, widgetsToAdd } from '../devicelist.ts';
import { displayName } from '../format.ts';
import { toInput } from '../panels.ts';
import { ConfirmDialog } from './ConfirmDialog.tsx';

type Outcome = { id: string; ok: boolean; text: string };

/** Upgrades the agents of the chosen devices that can be, one call each, and says how each went. */
export function BulkUpgradeDialog({ devices, onClose }: { devices: Device[]; onClose: () => void }) {
  const withReauth = useWithReauth();
  const { upgradable, skipped } = upgradeTargets(devices);
  const [running, setRunning] = useState(false);
  const busy = useRef(false);
  // The devices whose upgrade went through, kept across retries so a retry never repeats them.
  const [done, setDone] = useState<ReadonlySet<string>>(new Set());
  const [failures, setFailures] = useState<Outcome[]>([]);
  const [stopped, setStopped] = useState(false);
  const todo = remainingIds(
    upgradable.map((d) => d.id),
    done,
  );

  const run = async () => {
    if (busy.current) {
      return;
    }
    busy.current = true;
    setRunning(true);
    const ok = new Set(done);
    const failed: Outcome[] = [];
    let halted = false;
    for (const id of todo) {
      try {
        await withReauth(() => upgradeApi.upgrade(id));
        ok.add(id);
      } catch (e) {
        failed.push({ id, ok: false, text: e instanceof Error ? e.message : 'failed' });
        if (e instanceof ApiError && stopsBulkRun(e.code)) {
          halted = true;
          break;
        }
      }
    }
    setDone(ok);
    setFailures(failed);
    setStopped(halted);
    setRunning(false);
    busy.current = false;
  };

  const name = (id: string) => {
    const d = devices.find((x) => x.id === id);
    return d ? displayName(d) : id;
  };
  const finished = done.size > 0 && todo.length === 0;
  return (
    <ConfirmDialog
      title={`Upgrade ${String(upgradable.length)} ${upgradable.length === 1 ? 'agent' : 'agents'}`}
      actionClass="dangerous"
      confirmLabel={done.size > 0 ? `Retry ${String(todo.length)}` : 'Upgrade'}
      pendingLabel="Upgrading…"
      pending={running}
      confirmDisabled={todo.length === 0}
      asksPassword
      error={
        failures.length > 0
          ? `${stopped ? 'Stopped: the password was not accepted. ' : ''}${String(failures.length)} failed: ${failures.map((o) => `${name(o.id)} (${o.text})`).join('; ')}${done.size > 0 ? `. ${String(done.size)} already started and will not be upgraded again.` : ''}`
          : undefined
      }
      done={
        finished ? (
          <>
            Started the upgrade of {String(done.size)} {done.size === 1 ? 'agent' : 'agents'}; each restarts on the
            hub&apos;s version and comes back within a minute or two.
          </>
        ) : undefined
      }
      onConfirm={() => {
        void run();
      }}
      onClose={onClose}
    >
      {upgradable.length > 0 ? (
        <>
          <p>
            Each agent downloads the hub&apos;s version, checks it and restarts. Each upgrade is decided by policy and
            audited on its own.
          </p>
          <ul>
            {upgradable.map((d) => (
              <li key={d.id}>
                <strong>{displayName(d)}</strong>{' '}
                <span className="muted small">
                  {d.agent_version?.agent} to {d.agent_version?.hub}
                </span>
              </li>
            ))}
          </ul>
        </>
      ) : (
        <p>None of the chosen devices can be upgraded from here.</p>
      )}
      {skipped.length > 0 ? (
        <p className="muted small">
          Skipped: {skipped.map(displayName).join(', ')}. A device must be online, behind the hub&apos;s version, with
          an agent that upgrades itself.
        </p>
      ) : null}
    </ConfirmDialog>
  );
}

const newPanel = '';

/** Adds the chosen devices to a panel, or to a new one, in one save. */
export function AddToPanelDialog({ devices, onClose }: { devices: Device[]; onClose: () => void }) {
  const panels = usePanels();
  const save = useSavePanel();
  const [target, setTarget] = useState(newPanel);
  const [name, setName] = useState('');
  const existing = panels.data?.find((p) => p.id === target);
  const ids = devices.map((d) => d.id);
  const fresh = existing ? widgetsToAdd(existing.widgets, ids).length : ids.length;
  const nameMissing = existing === undefined && name.trim() === '';

  return (
    <ConfirmDialog
      title={`Add ${String(devices.length)} ${devices.length === 1 ? 'device' : 'devices'} to a panel`}
      actionClass="safe"
      confirmLabel="Add to panel"
      pendingLabel="Saving…"
      pending={save.isPending}
      confirmDisabled={nameMissing || fresh === 0}
      error={save.isError ? save.error.message : panels.isError ? `Could not load panels: ${panels.error.message}` : undefined}
      done={save.isSuccess ? <>Saved. A panel shows a device read-only; add its restart buttons on the Panels page.</> : undefined}
      onConfirm={() => {
        const base = existing ? toInput(existing) : { name: name.trim(), widgets: [] };
        save.mutate({
          id: existing?.id,
          panel: { ...base, widgets: [...base.widgets, ...widgetsToAdd(base.widgets, ids)] },
        });
      }}
      onClose={onClose}
    >
      <p>
        {devices.map(displayName).join(', ')} {devices.length === 1 ? 'is' : 'are'} added to the panel, as devices a
        guest sees and cannot act on.
      </p>
      <label className="field">
        <span className="field-label">Panel</span>
        <select
          value={target}
          onChange={(e) => {
            setTarget(e.target.value);
          }}
        >
          <option value={newPanel}>New panel</option>
          {(panels.data ?? []).map((p) => (
            <option key={p.id} value={p.id}>
              {p.name}
            </option>
          ))}
        </select>
      </label>
      {existing ? (
        fresh === 0 ? (
          <p className="muted small">All of them are in this panel already.</p>
        ) : null
      ) : (
        <label className="field">
          <span className="field-label">Name of the new panel</span>
          <input
            type="text"
            value={name}
            autoComplete="off"
            onChange={(e) => {
              setName(e.target.value);
            }}
          />
        </label>
      )}
    </ConfirmDialog>
  );
}
