import { useState } from 'react';
import { ApiError } from '../api/client.ts';
import { useCreateJoinToken } from '../api/cluster.ts';
import { refusalMessage, type ClusterRole } from '../cluster.ts';
import { Command } from './AddDeviceDialog.tsx';
import { Modal } from './Modal.tsx';
import { Alert, Button, KeyValuePairs, StatusIndicator, Wizard } from './ui/index.tsx';

const ttls = [
  { value: '15m', label: '15 minutes' },
  { value: '1h', label: '1 hour' },
  { value: '6h', label: '6 hours' },
  { value: '24h', label: '24 hours' },
];

const allRoles: { role: ClusterRole; label: string; hint: string }[] = [
  { role: 'storage', label: 'Storage', hint: 'Holds a copy of the cluster’s data. Never receives the hub CA’s private key.' },
  { role: 'master', label: 'Master (receives the CA key)', hint: 'Serves the UI, the API and the agents, and can issue certificates every hub and agent trusts.' },
];

/**
 * Adds a hub as a wizard: roles, expiry, review, then the join token and its command, shown once.
 * Creating the token is dangerous: it is decided by policy, asks the password again and is audited.
 */
export function AddHubDialog({ onClose }: { onClose: () => void }) {
  const create = useCreateJoinToken();
  const [ttl, setTtl] = useState('15m');
  const [roles, setRoles] = useState<ClusterRole[]>(['storage', 'master']);
  const tok = create.data;
  const err = create.error;
  const ttlLabel = ttls.find((t) => t.value === ttl)?.label ?? ttl;

  return (
    <Modal className="dialog dialog-wide" labelledBy="add-hub-title" onClose={onClose}>
      <header className="dialog-head">
        <h2 id="add-hub-title">Add a hub</h2>
        <button className="btn btn-ghost icon-btn" type="button" aria-label="Close" onClick={onClose}>
          ✕
        </button>
      </header>

      {tok ? (
        <div className="form">
          <Command label="On the new hub, with an empty data dir" value={tok.join_command} />
          <p className="muted small">
            Single use · expires at{' '}
            {new Date(tok.expires_at).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })} · joins through
            this master ({tok.hub_url})
          </p>
          <Alert type="warning" header="Shown once">
            The token cannot be shown again. Copy the command now; anyone who has it can join a hub to this cluster until it is used or
            expires.
          </Alert>
          <p className="muted small">
            The other hubs reach the new one at its hostname on port 7444; add <code>--cluster-advertise host:port</code>{' '}
            if they cannot. It appears in the members above once it has joined.
          </p>
          <div className="form-actions">
            <Button variant="primary" onClick={onClose}>
              Done
            </Button>
          </div>
        </div>
      ) : (
        <Wizard
          label="Add a hub"
          steps={[
            {
              title: 'Roles',
              description: 'What the new hub may do in the cluster. The token is bound to these: it takes at most them, and only those its own --allow-roles allow too.',
              invalidReason: roles.length === 0 ? 'Pick at least one role.' : undefined,
              content: (
                <fieldset className="field join-roles">
                  <legend>Roles the token grants the new hub</legend>
                  <div className="join-roles-options">
                    {allRoles.map(({ role, label, hint }) => (
                      <label key={role}>
                        <input
                          type="checkbox"
                          checked={roles.includes(role)}
                          onChange={(e) => {
                            setRoles(e.target.checked ? [...roles, role] : roles.filter((r) => r !== role));
                          }}
                        />
                        <span>
                          {label}
                          <span className="muted small"> {hint}</span>
                        </span>
                      </label>
                    ))}
                  </div>
                </fieldset>
              ),
            },
            {
              title: 'Expiry',
              description: 'The token is single use; it also stops working after this long.',
              content: (
                <label className="field">
                  <span className="field-label">Token expires after</span>
                  <select
                    value={ttl}
                    onChange={(e) => {
                      setTtl(e.target.value);
                    }}
                  >
                    {ttls.map((t) => (
                      <option key={t.value} value={t.value}>
                        {t.label}
                      </option>
                    ))}
                  </select>
                </label>
              ),
            },
          ]}
          reviewTitle="Review and create"
          submitLabel="Create join token"
          submitting={create.isPending}
          error={err ? (err instanceof ApiError ? refusalMessage(err.code, err.message) : err.message) : undefined}
          onSubmit={() => {
            create.mutate({ ttl, roles });
          }}
          onCancel={onClose}
          review={
            <>
              <KeyValuePairs
                columns={2}
                items={[
                  { label: 'Roles', value: roles.join(', ') },
                  { label: 'Expires after', value: ttlLabel },
                  { label: 'Risk', value: <StatusIndicator type="error">Risky</StatusIndicator> },
                ]}
              />
              <section className="plan" aria-label="What this does">
                {roles.includes('master') ? (
                  <p>
                    A hub that joins with this token as a master receives the hub CA&apos;s private key: it can then issue certificates
                    every hub and agent trusts. Treat the token like the CA key itself.
                  </p>
                ) : (
                  <p>
                    The new hub joins as a storage member only: it never receives the hub CA&apos;s private key, whatever it asks for. It
                    can still hold a copy of the cluster&apos;s data.
                  </p>
                )}
                <p className="muted small">
                  You will be asked for the admin password, unless you entered it in the last few minutes. If policy holds this action,
                  approve it on the Approvals page.
                </p>
              </section>
            </>
          }
        />
      )}
    </Modal>
  );
}
