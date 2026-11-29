import { useEffect, useState } from 'react';
import { useAutomations } from '../api/automations.ts';
import { AutomationEditor } from './AutomationEditor.tsx';
import './AutomationsPage.css';
import { Tip } from './Tip.tsx';
import { builtInAutomations } from '../home.ts';
import { automationTemplates, templateOf, type Template } from '../templates.ts';
import { TemplatePicker } from './TemplatePicker.tsx';
import { TemplateStart } from './TemplateSetup.tsx';
import { ResumeDrafts } from './ResumeDrafts.tsx';
import { EmptyState, PageHeader, Section } from './ui/index.tsx';
import { buttonClass } from './ui/classes.ts';

const editRoute = '#/automations/edit/';
const newRoute = '#/automations/new';
const templateRoute = '#/automations/new/';

const templateHref = (t: Template) => templateRoute + encodeURIComponent(t.id);

/** Where a kept draft opens again, by what its editor was opened with. */
const draftHref = (name: string) =>
  name === 'new'
    ? newRoute
    : name.startsWith('new:')
      ? templateRoute + encodeURIComponent(name.slice(4))
      : editRoute + encodeURIComponent(name);

/** The automations list, or the editor the URL hash opens. */
export default function AutomationsPage() {
  const [hash, setHash] = useState(() => window.location.hash);
  useEffect(() => {
    const onHash = () => {
      setHash(window.location.hash);
    };
    window.addEventListener('hashchange', onHash);
    return () => {
      window.removeEventListener('hashchange', onHash);
    };
  }, []);

  if (hash === newRoute) {
    return <AutomationEditor key="new" />;
  }
  if (hash.startsWith(templateRoute)) {
    const t = templateOf(automationTemplates, decodeURIComponent(hash.slice(templateRoute.length)));
    if (!t) {
      return <AutomationEditor key="new" />;
    }
    return (
      <TemplateStart
        key={t.id}
        template={t}
        kind="automation"
        back={{ href: '#/automations', label: 'Automations' }}
        editor={(yaml, pristine) => <AutomationEditor initial={yaml} pristine={pristine} draftName={`new:${t.id}`} />}
      />
    );
  }
  if (hash.startsWith(editRoute)) {
    const id = decodeURIComponent(hash.slice(editRoute.length));
    return <AutomationEditor key={id} id={id} />;
  }
  return <AutomationList />;
}

function AutomationList() {
  const automations = useAutomations();
  const list = automations.data ?? [];
  // The hub's own new-device alerts do not count: with only them, the templates are still offered.
  const own = list.filter((a) => !builtInAutomations.has(a.id)).length;

  return (
    <main className="content">
      <PageHeader
        title={
          <>
            Automations <Tip id="automations" />
          </>
        }
        description={
          automations.data
            ? list.length === 0
              ? 'No automations yet'
              : `${String(list.length)} automation${list.length === 1 ? '' : 's'}`
            : undefined
        }
        actions={
          <a className={buttonClass('primary')} href={newRoute}>
            New automation
          </a>
        }
      />

      <ResumeDrafts kind="automation" templates={automationTemplates} hrefOf={draftHref} />
      {automations.isError ? (
        <div className="error-box" role="alert">
          Could not load automations: {automations.error.message}
        </div>
      ) : automations.isPending ? (
        <p className="muted">Loading automations…</p>
      ) : list.length === 0 ? (
        <EmptyState
          title="Automate something"
          action={<TemplatePicker templates={automationTemplates} hrefOf={templateHref} label="Starter templates" />}
        >
          Start from a template: it opens in the editor, filled in, and nothing runs until you save it. Or import
          files with <code>hearth config import</code>.
        </EmptyState>
      ) : (
        <ul className="auto-list">
          {list.map((a) => (
            <li key={a.file} className="auto-list-item">
              <div className="auto-list-main">
                {/* Called by its name; its id is the small print. */}
                {a.id ? (
                  <a className="name" href={`${editRoute}${encodeURIComponent(a.id)}`}>
                    {a.description || a.id}
                  </a>
                ) : (
                  <span className="name">{a.description || a.file}</span>
                )}
                <span className="muted small mono">{a.id || a.file}</span>
                {a.problems.map((p) => (
                  <span key={`${String(p.line)}:${p.message}`} className="error">
                    {p.line > 0 ? `Line ${String(p.line)}: ` : ''}
                    {p.message}
                  </span>
                ))}
              </div>
              <span className="muted small auto-list-meta">
                {a.problems.length > 0
                  ? 'Invalid'
                  : `${String(a.triggers)} trigger${a.triggers === 1 ? '' : 's'}, ${String(a.actions)} action${a.actions === 1 ? '' : 's'}`}
              </span>
            </li>
          ))}
        </ul>
      )}
      {list.length > 0 && own === 0 ? (
        <Section
          title="Start from a template"
          description="It opens in the editor, filled in. Nothing runs until you save it."
        >
          <TemplatePicker templates={automationTemplates} hrefOf={templateHref} label="Starter templates" />
        </Section>
      ) : null}
    </main>
  );
}
