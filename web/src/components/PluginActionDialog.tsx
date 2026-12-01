// The dialog a hub plugin's risky or held command asks in first (pluginActions.tsx).

import { classHint, classLabel, classTone } from '../actionclass.ts';
import type { PolicyDecision } from '../api/plugins.ts';
import { navPage } from '../nav.ts';
import { passwordNote } from '../plugincommands.ts';
import { Modal } from './Modal.tsx';
import { TierBadge } from './PluginBits.tsx';
import type { Pending, SectionContext } from './pluginActions.tsx';

/**
 * Asks before a risky command, or one policy holds: what it does, from the manifest (the plugin's
 * own words only in its description), its class and tier, and on what. Once sent, a held command
 * waits here until an operator approves or denies it.
 */
export function ActionDialog({
  ctx,
  pending: p,
  decision,
  state,
  output,
  error,
  onRun,
  onClose,
}: {
  ctx: SectionContext;
  pending: Pending;
  decision: PolicyDecision;
  state: 'idle' | 'running' | 'done' | 'failed';
  output?: string;
  error?: string;
  onRun: () => void;
  onClose: () => void;
}) {
  const held = decision === 'confirm';
  return (
    <Modal className="dialog" labelledBy="pv-action-title" onClose={onClose}>
      <header className="dialog-head">
        <div>
          <h2 id="pv-action-title">
            {p.action.label}
            {p.target ? ` · ${p.target}` : ''}
          </h2>
          <p className="muted small">
            {ctx.label ?? ctx.view.name} {ctx.view.version} <TierBadge tier={ctx.view.tier} />
          </p>
        </div>
        <button className="btn btn-ghost icon-btn" type="button" aria-label="Close" onClick={onClose}>
          ✕
        </button>
      </header>
      <form
        className="form"
        onSubmit={(e) => {
          e.preventDefault();
          onRun();
        }}
      >
        <section className="plan" aria-label="What this does">
          <div className="plan-head">
            <span className="muted small">
              Runs <span className="mono">{p.spec.name}</span>
              {p.req.device ? (
                <>
                  {' '}
                  on <span className="mono">{p.req.device}</span>
                </>
              ) : null}
              {ctx.view.instances === 'many' && p.instance ? (
                <>
                  {' '}
                  of connection <span className="mono">{p.instance}</span>
                </>
              ) : null}
            </span>
            <span className={`pill ${classTone(p.spec.class)}`} title={classHint(p.spec.class)}>
              {classLabel(p.spec.class)}
            </span>
          </div>
          <p>{p.spec.description || `Sends ${p.spec.name} to the plugin.`}</p>
          {p.req.args ? (
            <p className="muted small">
              With <span className="mono">{JSON.stringify(p.req.args)}</span>
            </p>
          ) : null}
        </section>
        {state === 'running' ? (
          <div className="warn-box pv-waiting" role="status">
            {held ? (
              <>
                <strong>Waiting for approval.</strong> An operator approves or denies it on the{' '}
                <a href={navPage('approvals').hash} target="_blank" rel="noreferrer">
                  Approvals page
                </a>
                ; this dialog waits for the answer and runs it then.
              </>
            ) : (
              'Waiting for the plugin to answer…'
            )}
          </div>
        ) : state === 'done' ? (
          <div className="ok-box" role="status">
            {output ? <pre className="plugin-output">{output}</pre> : 'Done.'}
          </div>
        ) : state === 'failed' ? (
          <div className="error-box" role="alert">
            {error}
          </div>
        ) : held ? (
          <p className="muted small">Policy holds {classLabel(p.spec.class).toLowerCase()} plugin commands for approval: it runs once an operator approves it.</p>
        ) : null}
        {state === 'idle' && passwordNote(p.spec.class) ? (
          <p className="muted small" role="note">
            {passwordNote(p.spec.class)}
          </p>
        ) : null}
        <div className="form-actions">
          <button className="btn btn-ghost" type="button" onClick={onClose}>
            {state === 'idle' ? 'Cancel' : 'Close'}
          </button>
          {state === 'idle' ? (
            <button className={`btn ${p.spec.class === 'dangerous' ? 'btn-danger' : 'btn-primary'}`} type="submit">
              {held ? 'Ask for approval' : p.action.label}
            </button>
          ) : null}
        </div>
      </form>
    </Modal>
  );
}
