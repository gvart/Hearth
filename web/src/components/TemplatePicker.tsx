import { useNotifyChannels } from '../api/hooks.ts';
import type { Template } from '../templates.ts';
import './TemplatePicker.css';

/** Starter templates as cards: each opens the editor filled in. Nothing is saved until you save there. */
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
        <li key={t.id}>
          <a className="template" href={hrefOf(t)}>
            <span className="template-title">{t.title}</span>
            <span className="muted small">{t.detail}</span>
            {t.needs ? <span className="muted small">Needs: {t.needs}</span> : null}
            <span className="template-use small" aria-hidden="true">
              Use template →
            </span>
          </a>
          {t.needsChannel && noChannel ? (
            <p className="template-need small">
              It notifies you: <a href="#/notifications">Set up a channel</a>, or add one as you use it.
            </p>
          ) : null}
        </li>
      ))}
    </ul>
  );
}
