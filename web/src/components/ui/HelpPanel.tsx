import { useEffect, useRef } from 'react';
import { docsURL } from '../../docs.ts';
import { tips, type TipId } from '../../tips.ts';
import { helpPanelId } from './helpcontext.ts';
import { Icon } from './Icon.tsx';
import './helppanel.css';

/**
 * The help drawer an Info link opens, on the right: the tip's text and a link to the docs. Focus
 * moves into it when it opens (it is non-modal: the page stays usable), Escape or its close button closes it, and
 * the focus goes back to the link that opened it.
 */
export function HelpPanel({ id, opener, onClose }: { id: TipId; opener: HTMLElement | null; onClose: () => void }) {
  const tip = tips[id];
  const panel = useRef<HTMLElement>(null);
  useEffect(() => {
    panel.current?.querySelector<HTMLElement>('button')?.focus();
    return () => {
      if (opener?.isConnected) {
        opener.focus();
      }
    };
  }, [opener]);
  return (
    <aside
      ref={panel}
      id={helpPanelId}
      className="help-panel"
      role="dialog"
      aria-modal="false"
      aria-labelledby="help-title"
      onKeyDown={(e) => {
        if (e.key === 'Escape') {
          e.stopPropagation();
          onClose();
        }
      }}
    >
      <header className="help-head">
        <h2 id="help-title">About {tip.about}</h2>
        <button type="button" className="btn btn-ghost icon-btn" aria-label="Close help" onClick={onClose}>
          <Icon name="close" size={16} />
        </button>
      </header>
      <div className="help-body">
        {tip.lines.map((line) => (
          <p key={line}>{line}</p>
        ))}
        {tip.docs ? (
          <p>
            <a href={docsURL(tip.docs)} target="_blank" rel="noreferrer">
              Read the docs
            </a>
          </p>
        ) : null}
      </div>
    </aside>
  );
}
