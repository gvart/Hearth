// Small parts every plugin screen draws: the tier badge, the risk line, and the red notice a custom plugin carries.

import type { ReactNode } from 'react';
import type { RegistryEntry } from '../api/pluginregistry.ts';
import { riskOf, riskReasons, riskTone, tierInfo, type ReachEntry } from '../pluginregistry.ts';

/** Official, Community or Custom, with one line on hover (and for a screen reader) saying who vouches for it. */
export function TierBadge({ tier }: { tier: string | undefined }) {
  const t = tierInfo(tier);
  const tone = { accent: 'pill-accent', neutral: 'pill-muted', danger: 'pill-bad' }[t.tone];
  return (
    <span className={`pill ${tone}`} title={t.about} aria-label={`${t.label}: ${t.about}`}>
      {t.label}
    </span>
  );
}

/** The risk of a plugin in plain words: a word for its level (left out where a dialog shows it), then what it can do. */
export function RiskLine({ entry, pill = true }: { entry: ReachEntry & Pick<RegistryEntry, 'risk'>; pill?: boolean }) {
  const r = riskOf(entry);
  return (
    <span className="registry-risk small" title={riskReasons(entry)}>
      {pill ? (
        <>
          <span className={`pill ${riskTone[r.level]}`}>{r.label}</span>{' '}
        </>
      ) : null}
      <span className="muted">{r.words}</span>
    </span>
  );
}

/**
 * The plugin's trust rating as a pill (Low, Medium or High access): what the plugin may reach, as the
 * hub rates it. Not an action's class (View only, Safe, Risky), which policy decides each command on.
 */
export function RiskPill({ entry }: { entry: ReachEntry & Pick<RegistryEntry, 'risk'> }) {
  const r = riskOf(entry);
  const why = riskReasons(entry);
  return (
    <span className={`pill ${riskTone[r.level]}`} title={`The plugin’s rating: what it may reach.${why ? ` ${why}` : ''}`}>
      {r.label}
    </span>
  );
}

/** A red box that says what a custom plugin is: nobody reviewed it. */
export function CustomNotice({ children }: { children?: ReactNode }) {
  return (
    <div className="registry-custom" role="note">
      <strong>Custom: not reviewed by anyone.</strong>{' '}
      {children ?? 'Hearth cannot vouch for it. Install it only if you trust its author and have read what it asks for.'}
    </div>
  );
}
