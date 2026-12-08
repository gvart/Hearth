import { denialReason, preflightHeader, type Preflight } from '../runstatus.ts';
import { Alert } from './ui/index.tsx';
import './RunOutput.css';

type What = 'automation' | 'runbook';

/**
 * The steps policy refuses, each with why, those it holds for approval, and what to do about a
 * refusal: trust the automation or runbook with risky actions, or have them wait, on the Policy page.
 */
export function PreflightBody({ preflight, what }: { preflight: Preflight; what: What }) {
  return (
    <>
      <ul className="preflight-list">
        {preflight.denied.map((s) => (
          <li key={`deny-${s.label}`}>
            <strong>{s.label}</strong> will be denied: {denialReason(s.reason, what)}.
          </li>
        ))}
        {preflight.held.map((s) => (
          <li key={`hold-${s.label}`}>
            <strong>{s.label}</strong> will wait for approval in Approvals.
          </li>
        ))}
      </ul>
      {preflight.denied.length > 0 ? (
        <p className="small">
          To let it run, trust this {what} with risky actions, or have them wait for approval, on the{' '}
          <a href="#/settings/policy">Policy page</a>.
        </p>
      ) : null}
    </>
  );
}

/** Says, before anything runs, where policy will stop or hold a run, as policy stands now. */
export function PreflightAlert({ preflight, what }: { preflight: Preflight; what: What }) {
  const header = preflightHeader(preflight, what);
  if (!header) {
    return null;
  }
  return (
    <Alert type={preflight.denied.length > 0 ? 'warning' : 'info'} header={header}>
      <PreflightBody preflight={preflight} what={what} />
    </Alert>
  );
}
