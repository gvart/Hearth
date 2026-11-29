// Small parts every plugin screen draws: the tier badge, the risk line, and the red notice a custom plugin carries.

import type { ReactNode } from 'react';
import type { RegistryEntry } from '../api/pluginregistry.ts';
import { riskOf, tierInfo } from '../pluginregistry.ts';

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

/** The risk of a plugin in plain words: a word for its level, then what it can do. */
export function RiskLine({ entry }: { entry: Pick<RegistryEntry, 'runtime' | 'http_allow'> }) {
  const r = riskOf(entry);
  const tone = { low: 'pill-ok', medium: 'pill-warn', high: 'pill-bad' }[r.level];
  return (
    <span className="registry-risk small">
      <span className={`pill ${tone}`}>{r.label}</span> <span className="muted">{r.words}</span>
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
