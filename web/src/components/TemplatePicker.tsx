import { useNotifyChannels } from '../api/hooks.ts';
import { connectPlatformHash } from '../nav.ts';
import type { Template } from '../templates.ts';
import './TemplatePicker.css';

/**
 * Starter templates as cards of equal height: each opens the editor filled in, and nothing is saved
 * until you save there. A template that notifies says so on its card while the hub has no channel.
 */
export function TemplatePicker({
  templates,
  hrefOf,
  label,
}: {
  templates: Template[];
  hrefOf: (t: Template) => string;
  label: string;
}) {
  const channels = useNotifyChannels();
  const noChannel = channels.isSuccess && channels.data.length === 0;
  return (
    <ul className="templates" aria-label={label}>
      {templates.map((t) => (
        <li key={t.id} className="template">
          <span className="template-title">{t.title}</span>
          <span className="muted small">{t.detail}</span>
          {t.needs ? <span className="muted small">Needs: {t.needs}</span> : null}
          {t.needsChannel && noChannel ? (
            <span className="template-need small">
              It notifies you: <a href={`${connectPlatformHash}?category=notify&return=${encodeURIComponent(window.location.hash)}`}>Set up a channel</a>, or add one as you use it.
            </span>
          ) : null}
          {/* The whole card opens the template; the channel link above sits over it. */}
          <a className="template-use small" href={hrefOf(t)} aria-label={`Use template: ${t.title}`}>
            Use template →
          </a>
        </li>
      ))}
    </ul>
  );
}
