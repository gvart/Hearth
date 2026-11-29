import type { Template } from '../templates.ts';
import './TemplatePicker.css';

/** Starter templates as cards: each opens the editor filled in. Nothing is saved until you save there. */
export function TemplatePicker({ templates, hrefOf, label }: { templates: Template[]; hrefOf: (t: Template) => string; label: string }) {
  return (
    <ul className="templates" aria-label={label}>
      {templates.map((t) => (
        <li key={t.id}>
          <a className="template" href={hrefOf(t)}>
            <span className="template-title">{t.title}</span>
            <span className="muted small">{t.detail}</span>
            <span className="template-use small" aria-hidden="true">
              Use template →
            </span>
          </a>
        </li>
      ))}
    </ul>
  );
}
