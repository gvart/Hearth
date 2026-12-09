import { useState } from 'react';
import type { CreatedPanelLink, Device, Panel, PanelInput } from '../api/client.ts';
import {
  useCreatePanelLink,
  useDeletePanel,
  useDevices,
  usePanels,
  useRevokePanelLink,
  useSavePanel,
  useShareOrigin,
} from '../api/hooks.ts';
import { isRevoked } from '../devicelist.ts';
import { displayName, formatDateTime, statusLabel } from '../format.ts';
import { navPage, newPanelHash } from '../nav.ts';
import { addDevice, linkExpiries, moveWidget, restartServices, shareURL, toggleRestart, toInput } from '../panels.ts';
import { Command } from './AddDeviceDialog.tsx';
import { ConfirmDialog } from './ConfirmDialog.tsx';
import { DashboardTokens } from './DashboardTokens.tsx';
import { Modal } from './Modal.tsx';
import { StatusDot } from './StatusDot.tsx';
import './PanelsPage.css';
import {
  Alert,
  Button,
  EmptyState,
  FormField,
  KeyValuePairs,
  PageHeader,
  StatusIndicator,
  Wizard,
} from './ui/index.tsx';
import { leaveTo } from './ui/leave.ts';
import { toast } from './ui/toasts.ts';
import { useLeaveGuard } from './ui/useLeaveGuard.tsx';
import { loadErrorText } from '../pageerror.ts';

/**
 * Guest and kiosk panels: a few devices and the restarts a guest may take on
 * them, opened by a share link with no login (docs/panels.md).
 */
export function PanelsPage({ creating = false }: { creating?: boolean }) {
  const panels = usePanels();
  const devices = useDevices();
  const [editing, setEditing] = useState<Panel | null>(null);
  const [sharing, setSharing] = useState<Panel | null>(null);
  const [tab, setTab] = useState<'panels' | 'tokens'>('panels');
  // The delete lives here, not on the card, so its reach is still shown
  // once the deleted panel's card is gone.
  const del = useDeletePanel();
  const [deletedName, setDeletedName] = useState('');
  const list = panels.data ?? [];
  const byId = new Map((devices.data ?? []).map((d) => [d.id, d]));

  // A new panel is built in steps, on a page of its own (#/panels/new), so a reload keeps it.
  if (creating) {
    return (
      <NewPanel
        devices={devices.data ?? []}
        onClose={() => {
          window.location.hash = navPage('panels').hash;
        }}
      />
    );
  }

  return (
    <main className="content">
      <PageHeader
        title="Panels"
        info="panels"
        description="Pages for a wall screen or a guest, opened by a link, and read-only tokens for dashboards."
        actions={
          tab === 'panels' ? (
            <Button
              variant="primary"
              onClick={() => {
                window.location.hash = newPanelHash;
              }}
            >
              New panel
            </Button>
          ) : undefined
        }
      />
      <div className="ui-tabs" role="tablist" aria-label="Panels or dashboard tokens">
        {(
          [
            { id: 'panels', label: 'Panels' },
            { id: 'tokens', label: 'Dashboard tokens' },
          ] as const
        ).map((t) => (
          <button
            key={t.id}
            type="button"
            role="tab"
            id={`panels-tab-${t.id}`}
            aria-selected={tab === t.id}
            aria-controls="panels-tabpanel"
            tabIndex={tab === t.id ? 0 : -1}
            onClick={() => {
              setTab(t.id);
            }}
            onKeyDown={(e) => {
              // Arrow keys move between the two tabs, as a tab list does.
              if (e.key === 'ArrowRight' || e.key === 'ArrowLeft') {
                const next = tab === 'panels' ? 'tokens' : 'panels';
                setTab(next);
                document.getElementById(`panels-tab-${next}`)?.focus();
              }
            }}
          >
            {t.label}
          </button>
        ))}
      </div>
      <div id="panels-tabpanel" role="tabpanel" aria-labelledby={`panels-tab-${tab}`}>

      {tab === 'tokens' ? (
        <DashboardTokens />
      ) : (
        <>
          {del.isSuccess && del.data ? (
            <p className="notice small" role="status">
              Deleted {deletedName}: {del.data.message}.
            </p>
          ) : null}

          {panels.isError ? (
            <Alert
              type="error"
              header="Could not load panels"
              action={<Button onClick={() => void panels.refetch()}>Retry</Button>}
            >
              {loadErrorText(panels.error)}
            </Alert>
          ) : panels.isPending ? (
            <p className="muted" role="status">
              Loading panels…
            </p>
          ) : list.length === 0 ? (
            <EmptyState
              title="No panels yet"
              action={
                <Button
                  onClick={() => {
                    window.location.hash = newPanelHash;
                  }}
                >
                  New panel
                </Button>
              }
            >
              Build one with the devices a guest or a wall screen should see, then share it. Guests can only take the
              restarts you allow, and the hub&apos;s policy decides each one again.
            </EmptyState>
          ) : (
            <div className="panel-list">
              {list.map((p) => (
                <PanelCard
                  key={p.id}
                  panel={p}
                  devices={byId}
                  onEdit={() => {
                    setEditing(p);
                  }}
                  onShare={() => {
                    setSharing(p);
                  }}
                  del={del}
                  onDelete={() => {
                    setDeletedName(p.name);
                    del.mutate(p.id);
                  }}
                />
              ))}
            </div>
          )}
        </>
      )}
      </div>

      {editing ? (
        <PanelEditor
          panel={editing}
          devices={devices.data ?? []}
          onClose={() => {
            setEditing(null);
          }}
        />
      ) : null}
      {sharing ? (
        <ShareDialog
          panel={sharing}
          onClose={() => {
            setSharing(null);
          }}
        />
      ) : null}
    </main>
  );
}

function PanelCard({
  panel,
  devices,
  onEdit,
  onShare,
  del,
  onDelete,
}: {
  panel: Panel;
  devices: Map<string, Device>;
  onEdit: () => void;
  onShare: () => void;
  /** The page's panel delete, shared by every card. */
  del: ReturnType<typeof useDeletePanel>;
  onDelete: () => void;
}) {
  const revoke = useRevokePanelLink();
  // The delete's error, if it was this panel's.
  const delError = del.isError && del.variables === panel.id ? del.error : null;
  const active = panel.links.filter((l) => l.status === 'active');
  const [deleting, setDeleting] = useState(false);
  const [revoking, setRevoking] = useState<string | null>(null);
  const buttons = panel.widgets.reduce((n, w) => n + w.actions.length, 0);

  return (
    <section className="panel-card" aria-labelledby={`panel-${panel.id}`}>
      <div className="panel-card-head">
        <h2 id={`panel-${panel.id}`}>{panel.name}</h2>
        <div className="row-actions">
          <button className="btn btn-small" type="button" onClick={onEdit}>
            Edit
          </button>
          <button className="btn btn-small btn-primary" type="button" onClick={onShare}>
            Share
          </button>
          <button
            className="btn btn-small btn-ghost"
            type="button"
            disabled={del.isPending}
            onClick={() => {
              setDeleting(true);
            }}
          >
            Delete
          </button>
        </div>
      </div>
      {panel.widgets.length === 0 ? (
        <p className="muted small">No devices yet.</p>
      ) : (
        <>
          <div className="panel-preview" role="img" aria-label={`What a guest sees on ${panel.name}`}>
            {panel.widgets.map((w) => {
              const d = devices.get(w.entity);
              const status = d?.status ?? 'unknown';
              return (
                <div key={w.id} className={status === 'online' ? 'mini-tile' : 'mini-tile mini-tile-off'}>
                  <span className="mini-tile-head">
                    <StatusDot status={status} />
                    <span className="name">{d ? displayName(d) : w.entity}</span>
                  </span>
                  <span className="muted small">{statusLabel(status)}</span>
                  {w.actions.map((a) => (
                    <span key={a.id} className="mini-btn">
                      Restart {a.service}
                    </span>
                  ))}
                </div>
              );
            })}
          </div>
          <p className="muted small">
            What a guest sees: {panel.widgets.length} device{panel.widgets.length === 1 ? '' : 's'}
            {buttons > 0 ? ` and ${String(buttons)} button${buttons === 1 ? '' : 's'}` : ', status only'}.
          </p>
        </>
      )}
      <h3 className="panel-links-head">
        Share links <span className="muted small">({active.length} active)</span>
      </h3>
      {panel.links.length === 0 ? (
        <p className="muted small">Not shared.</p>
      ) : (
        <ul className="panel-links">
          {panel.links.map((l) => (
            <li key={l.id}>
              <StatusIndicator type={l.status === 'active' ? 'success' : 'stopped'}>
                {l.status === 'active' ? 'Active' : l.status}
              </StatusIndicator>
              <span className="small muted">
                created {formatDateTime(l.created_at)}
                {l.expires_at ? `, expires ${formatDateTime(l.expires_at)}` : ', never expires'}
              </span>
              {l.status === 'active' ? (
                <Button
                  small
                  aria-label={`Revoke the link created ${formatDateTime(l.created_at)}`}
                  disabledReason={revoke.isPending ? 'Revoking it now.' : undefined}
                  onClick={() => {
                    revoke.reset();
                    setRevoking(l.id);
                  }}
                >
                  Revoke
                </Button>
              ) : null}
            </li>
          ))}
        </ul>
      )}
      {delError ? (
        <p className="error" role="alert">
          {delError.message}
        </p>
      ) : null}
      {revoke.data && !revoking ? (
        <p className="notice small" role="status">
          Revoked: {revoke.data.message}.
        </p>
      ) : null}
      {revoking ? (
        <ConfirmDialog
          title="Revoke a share link"
          actionClass="safe"
          confirmLabel="Revoke link"
          pendingLabel="Revoking…"
          pending={revoke.isPending}
          error={revoke.isError ? revoke.error.message : undefined}
          // A share link has no name of its own: the word is "confirm".
          typeToConfirm
          onConfirm={() => {
            revoke.mutate(
              { id: panel.id, link: revoking },
              {
                onSuccess: () => {
                  setRevoking(null);
                },
              },
            );
          }}
          onClose={() => {
            setRevoking(null);
          }}
        >
          Anyone using this link, a wall screen included, loses the panel at once. A revoked link cannot be
          brought back: make a new one.
        </ConfirmDialog>
      ) : null}
      {deleting ? (
        <ConfirmDialog
          title={`Delete ${panel.name}`}
          actionClass="safe"
          confirmLabel="Delete panel"
          pendingLabel="Deleting…"
          pending={del.isPending}
          error={delError?.message}
          onConfirm={() => {
            onDelete();
          }}
          onClose={() => {
            setDeleting(false);
          }}
        >
          The panel and every share link to it stop working at once
          {active.length > 0 ? ` (${String(active.length)} active)` : ''}. The devices on it are not touched.
        </ConfirmDialog>
      ) : null}
    </section>
  );
}

function PanelEditor({ panel, devices, onClose }: { panel: Panel; devices: Device[]; onClose: () => void }) {
  const save = useSavePanel();
  const [draft, setDraft] = useState<PanelInput>(() => toInput(panel));
  const [pick, setPick] = useState('');
  const byId = new Map(devices.map((d) => [d.id, d]));
  // A revoked device can never connect again: nothing a panel could show or restart.
  const available = devices.filter((d) => !isRevoked(d) && !draft.widgets.some((w) => w.entity === d.id));

  return (
    <Modal className="dialog dialog-wide" labelledBy="panel-editor-title" onClose={onClose}>
      <h2 id="panel-editor-title">{`Edit ${panel.name}`}</h2>
      <form
        className="form"
        onSubmit={(e) => {
          e.preventDefault();
          save.mutate({ id: panel.id, panel: draft }, { onSuccess: onClose });
        }}
      >
        <label className="field">
          Name
          <input
            value={draft.name}
            maxLength={100}
            required
            placeholder="Living room"
            onChange={(e) => {
              setDraft({ ...draft, name: e.target.value });
            }}
          />
        </label>

        <div className="panel-editor-widgets">
          {draft.widgets.length === 0 ? <p className="muted small">Add the devices this panel shows.</p> : null}
          {draft.widgets.map((w, i) => {
            const d = byId.get(w.entity);
            const services = restartServices(d);
            return (
              <div key={w.entity} className="panel-editor-widget">
                <div className="panel-editor-widget-head">
                  <StatusDot status={d?.status ?? 'unknown'} />
                  <strong>{d ? displayName(d) : w.entity}</strong>
                  <div className="row-actions">
                    <button
                      className="btn btn-small btn-ghost"
                      type="button"
                      aria-label="Move up"
                      disabled={i === 0}
                      onClick={() => {
                        setDraft(moveWidget(draft, i, -1));
                      }}
                    >
                      ↑
                    </button>
                    <button
                      className="btn btn-small btn-ghost"
                      type="button"
                      aria-label="Move down"
                      disabled={i === draft.widgets.length - 1}
                      onClick={() => {
                        setDraft(moveWidget(draft, i, 1));
                      }}
                    >
                      ↓
                    </button>
                    <button
                      className="btn btn-small btn-ghost"
                      type="button"
                      onClick={() => {
                        setDraft(moveWidget(draft, i, 0));
                      }}
                    >
                      Remove
                    </button>
                  </div>
                </div>
                {services.length === 0 ? (
                  <p className="muted small">
                    Shown read-only: this device allows no restart by name (list services under Restart services,
                    Restrict to…, in its Capabilities).
                  </p>
                ) : (
                  <fieldset className="panel-editor-actions">
                    <legend className="small muted">Guests may restart</legend>
                    {services.map((s) => (
                      <label key={s} className="check">
                        <input
                          type="checkbox"
                          checked={w.actions.some((a) => a.action === 'device.restart' && a.service === s)}
                          onChange={(e) => {
                            setDraft(toggleRestart(draft, i, s, e.target.checked));
                          }}
                        />
                        <span className="mono">{s}</span>
                      </label>
                    ))}
                  </fieldset>
                )}
              </div>
            );
          })}
        </div>

        <div className="panel-editor-add">
          <label className="field">
            Add a device
            <select
              value={pick}
              onChange={(e) => {
                setPick(e.target.value);
              }}
            >
              <option value="">Choose a device…</option>
              {available.map((d) => (
                <option key={d.id} value={d.id}>
                  {displayName(d)}
                </option>
              ))}
            </select>
          </label>
          <button
            className="btn"
            type="button"
            disabled={pick === ''}
            onClick={() => {
              setDraft(addDevice(draft, pick));
              setPick('');
            }}
          >
            Add
          </button>
        </div>

        <p className="muted small">
          Only restarts can be offered, never anything risky. Each one a guest takes is decided by the hub&apos;s
          policy, under its rule for panel share links, and audited.
        </p>
        {save.isError ? (
          <p className="error" role="alert">
            {save.error.message}
          </p>
        ) : null}
        <div className="form-actions">
          <button className="btn btn-ghost" type="button" onClick={onClose}>
            Cancel
          </button>
          <button className="btn btn-primary" type="submit" disabled={save.isPending}>
            {save.isPending ? 'Saving…' : 'Save panel'}
          </button>
        </div>
      </form>
    </Modal>
  );
}

/** The restarts a guest may take on one device of a panel, as checkboxes, or why it has none. */
function RestartChoices({
  draft,
  index,
  device,
  onChange,
}: {
  draft: PanelInput;
  index: number;
  device: Device | undefined;
  onChange: (next: PanelInput) => void;
}) {
  const services = restartServices(device);
  const w = draft.widgets[index];
  if (!w) {
    return null;
  }
  return services.length === 0 ? (
    <p className="muted small">
      Shown read-only: this device allows no restart by name (list services under Restart services, Restrict to…, in
      its Capabilities).
    </p>
  ) : (
    <fieldset className="panel-editor-actions">
      <legend className="small muted">Guests may restart</legend>
      {services.map((svc) => (
        <label key={svc} className="check">
          <input
            type="checkbox"
            checked={w.actions.some((a) => a.action === 'device.restart' && a.service === svc)}
            onChange={(e) => {
              onChange(toggleRestart(draft, index, svc, e.target.checked));
            }}
          />
          <span className="mono">{svc}</span>
        </label>
      ))}
    </fieldset>
  );
}

/**
 * A new panel in three steps on a page of its own: its name and devices, the restarts a guest may
 * take, and a review. It saves with the same call as the edit dialog.
 */
function NewPanel({ devices, onClose }: { devices: Device[]; onClose: () => void }) {
  const save = useSavePanel();
  const [draft, setDraft] = useState<PanelInput>({ name: '', widgets: [] });
  const [pick, setPick] = useState('');
  const byId = new Map(devices.map((d) => [d.id, d]));
  // A revoked device can never connect again: nothing a panel could show or restart.
  const available = devices.filter((d) => !isRevoked(d) && !draft.widgets.some((w) => w.entity === d.id));
  const nameOf = (entity: string) => {
    const d = byId.get(entity);
    return d ? displayName(d) : entity;
  };
  const buttons = draft.widgets.reduce((n, w) => n + w.actions.length, 0);
  // A device chosen in the select but not added yet: Next says so, so it is not left out unnoticed.
  const picked = pick === '' ? undefined : byId.get(pick);
  // Once anything is typed or chosen, leaving (a link, Back, Cancel) asks first. Nothing is kept as a draft.
  const leaveGuard = useLeaveGuard(draft.name !== '' || draft.widgets.length > 0 || pick !== '', () => undefined, false);

  return (
    <main className="content">
      <PageHeader
        title="New panel"
        info="panels"
        description="Choose what a guest or a wall screen sees. Nothing is shared until you make a link."
      />
      <Wizard
        label="New panel"
        submitLabel="Create panel"
        submitting={save.isPending}
        error={save.isError ? save.error.message : undefined}
        onCancel={onClose}
        onSubmit={() => {
          save.mutate(
            { panel: draft },
            {
              onSuccess: () => {
                toast(`Created ${draft.name}`);
                leaveTo(navPage('panels').hash);
              },
            },
          );
        }}
        steps={[
          {
            title: 'Name and devices',
            description: 'The devices this panel shows, in this order.',
            invalidReason:
              draft.name.trim() === ''
                ? 'Give the panel a name.'
                : picked
                  ? `${displayName(picked)} is chosen but not added: press Add first.`
                  : undefined,
            content: (
              <>
                <FormField label="Name" constraintText="Up to 100 characters, such as Living room.">
                  <input
                    value={draft.name}
                    maxLength={100}
                    required
                    onChange={(e) => {
                      setDraft({ ...draft, name: e.target.value });
                    }}
                  />
                </FormField>
                <div className="panel-editor-add">
                  <FormField label="Add a device">
                    <select
                      value={pick}
                      onChange={(e) => {
                        setPick(e.target.value);
                      }}
                    >
                      <option value="">Choose a device…</option>
                      {available.map((d) => (
                        <option key={d.id} value={d.id}>
                          {displayName(d)}
                        </option>
                      ))}
                    </select>
                  </FormField>
                  <Button
                    disabledReason={pick === '' ? 'Choose a device first.' : undefined}
                    onClick={() => {
                      setDraft(addDevice(draft, pick));
                      setPick('');
                    }}
                  >
                    Add
                  </Button>
                </div>
                {draft.widgets.length === 0 ? <p className="muted small">No device yet: a panel may stay empty.</p> : null}
                <ul className="panel-new-devices">
                  {draft.widgets.map((w, i) => (
                    <li key={w.entity}>
                      <StatusDot status={byId.get(w.entity)?.status ?? 'unknown'} />
                      <strong>{nameOf(w.entity)}</strong>
                      <span className="row-actions">
                        <Button
                          small
                          variant="ghost"
                          aria-label={`Move ${nameOf(w.entity)} up`}
                          disabledReason={i === 0 ? 'It is first already.' : undefined}
                          onClick={() => {
                            setDraft(moveWidget(draft, i, -1));
                          }}
                        >
                          ↑
                        </Button>
                        <Button
                          small
                          variant="ghost"
                          aria-label={`Move ${nameOf(w.entity)} down`}
                          disabledReason={i === draft.widgets.length - 1 ? 'It is last already.' : undefined}
                          onClick={() => {
                            setDraft(moveWidget(draft, i, 1));
                          }}
                        >
                          ↓
                        </Button>
                        <Button
                          small
                          variant="ghost"
                          onClick={() => {
                            setDraft(moveWidget(draft, i, 0));
                          }}
                        >
                          Remove
                        </Button>
                      </span>
                    </li>
                  ))}
                </ul>
              </>
            ),
          },
          {
            title: 'Allowed restarts',
            optional: true,
            description: (
              <>
                Only restarts can be offered, never anything risky. Each one a guest takes is decided by the
                hub&apos;s policy, under its rule for panel share links, and audited.
              </>
            ),
            content:
              draft.widgets.length === 0 ? (
                <p className="muted">Add a device in the first step to offer a restart on it.</p>
              ) : (
                <>
                  {draft.widgets.map((w, i) => (
                    <div key={w.entity} className="panel-editor-widget">
                      <div className="panel-editor-widget-head">
                        <StatusDot status={byId.get(w.entity)?.status ?? 'unknown'} />
                        <strong>{nameOf(w.entity)}</strong>
                      </div>
                      <RestartChoices draft={draft} index={i} device={byId.get(w.entity)} onChange={setDraft} />
                    </div>
                  ))}
                </>
              ),
          },
        ]}
        review={
          <KeyValuePairs
            columns={1}
            items={[
              { label: 'Name', value: draft.name },
              {
                label: 'Devices',
                value: draft.widgets.length === 0 ? undefined : draft.widgets.map((w) => nameOf(w.entity)).join(', '),
              },
              {
                label: 'A guest can',
                value:
                  buttons === 0
                    ? 'See their status only'
                    : `Take ${String(buttons)} restart${buttons === 1 ? '' : 's'}: ${draft.widgets
                        .flatMap((w) => w.actions.map((a) => `${a.service ?? ''} on ${nameOf(w.entity)}`))
                        .join(', ')}`,
              },
            ]}
          />
        }
      />
      {leaveGuard}
    </main>
  );
}

function ShareDialog({ panel, onClose }: { panel: Panel; onClose: () => void }) {
  const create = useCreatePanelLink();
  const [expiresIn, setExpiresIn] = useState('');
  const [created, setCreated] = useState<CreatedPanelLink | null>(null);
  const origin = useShareOrigin();

  return (
    <Modal className="dialog" labelledBy="share-panel-title" onClose={onClose}>
      <h2 id="share-panel-title">Share {panel.name}</h2>
      {created ? (
        <>
          <div className="notice" role="status">
            <strong>Copy the link now: it is shown only this once.</strong>
            <span>Anyone with it can see this panel and take the restarts it allows. Revoke it when done.</span>
          </div>
          {origin ? (
            <>
              <Command label="Guest link" value={shareURL(origin, created.path, false)} />
              <Command label="Kiosk link (full screen, for a wall display)" value={shareURL(origin, created.path, true)} />
            </>
          ) : null}
          <div className="form-actions">
            <button className="btn btn-primary" type="button" onClick={onClose}>
              Done
            </button>
          </div>
        </>
      ) : (
        <form
          className="form"
          onSubmit={(e) => {
            e.preventDefault();
            create.mutate({ id: panel.id, expiresIn }, { onSuccess: setCreated });
          }}
        >
          <label className="field">
            Link lasts
            <select
              value={expiresIn}
              onChange={(e) => {
                setExpiresIn(e.target.value);
              }}
            >
              {linkExpiries.map((x) => (
                <option key={x.value} value={x.value}>
                  {x.label}
                </option>
              ))}
            </select>
          </label>
          {create.isError ? (
            <p className="error" role="alert">
              {create.error.message}
            </p>
          ) : null}
          <div className="form-actions">
            <button className="btn btn-ghost" type="button" onClick={onClose}>
              Cancel
            </button>
            <button className="btn btn-primary" type="submit" disabled={create.isPending}>
              Create link
            </button>
          </div>
        </form>
      )}
    </Modal>
  );
}
