import { useEffect, useMemo, useState } from 'react';
import { useAllAutomationRuns } from '../api/admin.ts';
import { useAutomations, type AutomationSummary } from '../api/automations.ts';
import { AutomationEditor } from './AutomationEditor.tsx';
import { DuplicateAutomation, TestAutomationDialog } from './AutomationRowActions.tsx';
import { DeleteAutomationDialog, RunNowButton } from './AutomationRuns.tsx';
import './AutomationsPage.css';
import { builtInAutomations } from '../home.ts';
import { newestRuns } from '../automations/lastrun.ts';
import { heldRuns, type HeldRun } from '../automations/runlabels.ts';
import { useApprovals } from '../api/hooks.ts';
import { runNowBlockedReason } from '../automations/runnow.ts';
import { relativeTime } from '../format.ts';
import { indicatorOf, runStatus } from '../runstatus.ts';
import { automationTemplates, templateOf, type Template } from '../templates.ts';
import { TemplatePicker } from './TemplatePicker.tsx';
import { TemplateStart } from './TemplateSetup.tsx';
import { ResumeDrafts } from './ResumeDrafts.tsx';
import { toast } from './ui/toasts.ts';
import { Alert, Button, EmptyState, PageHeader, Section, StatusIndicator, Table } from './ui/index.tsx';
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
  // Without a query: the notification wizard returns here with ?channel=<id>, which the picker reads.
  const [hash, setHash] = useState(() => window.location.hash.split('?')[0] ?? '');
  useEffect(() => {
    const onHash = () => {
      setHash(window.location.hash.split('?')[0] ?? '');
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

/** Why Run now is off for an automation of the list, if it is. */
const runReason = (a: AutomationSummary) => runNowBlockedReason({ saved: true, invalid: a.problems.length > 0, manual: a.manual });

/** What a row says about an automation's problems, or how many triggers and actions it has. */
const shape = (a: AutomationSummary) =>
  a.problems.length > 0
    ? 'Invalid'
    : `${String(a.triggers)} trigger${a.triggers === 1 ? '' : 's'}, ${String(a.actions)} action${a.actions === 1 ? '' : 's'}`;

function AutomationList() {
  const automations = useAutomations();
  // One read of the newest runs of every automation, not one per row (the hub keeps the last 100).
  const runs = useAllAutomationRuns();
  const list = useMemo(() => automations.data ?? [], [automations.data]);
  const last = useMemo(() => newestRuns(runs.data ?? [], (r) => r.automation_id), [runs.data]);
  // A run a step of which waits for an approval is not recorded yet: its pending approval says so.
  const pending = useApprovals('pending').data;
  const held = useMemo(() => {
    const recorded = new Set((runs.data ?? []).map((r) => r.id));
    const out = new Map<string, HeldRun>();
    for (const a of list) {
      const h = a.id ? heldRuns(pending ?? [], a.id, recorded)[0] : undefined;
      if (h) {
        out.set(a.id, h);
      }
    }
    return out;
  }, [pending, runs.data, list]);
  const [now] = useState(Date.now);
  // The hub's own new-device alerts do not count: with only them, the templates are still offered.
  const own = list.filter((a) => !builtInAutomations.has(a.id)).length;
  const [testing, setTesting] = useState<AutomationSummary>();
  const [duplicating, setDuplicating] = useState<AutomationSummary>();
  const [deleting, setDeleting] = useState<AutomationSummary>();
  const [pickedFile, setPickedFile] = useState<string | null>(null);
  // The chosen automation, while it is still listed.
  const picked = list.find((a) => a.file === pickedFile && a.id !== '');
  const none = picked ? undefined : 'Choose an automation first';
  const ids = useMemo(() => list.map((a) => a.id), [list]);

  return (
    <main className="content">
      <PageHeader
        title="Automations"
        info="automations"
        description="When something happens, do something: a device goes offline, a schedule fires, a check fails."
        actions={
          <a className={buttonClass('primary')} href={newRoute}>
            New automation
          </a>
        }
      />

      <ResumeDrafts kind="automation" templates={automationTemplates} hrefOf={draftHref} />
      <Table<AutomationSummary>
        label="Automations"
        items={list}
        rowKey={(a) => a.file}
        loading={automations.isPending}
        error={
          automations.isError ? (
            <Alert
              type="error"
              header="Could not load automations"
              action={<Button onClick={() => void automations.refetch()}>Retry</Button>}
            >
              {automations.error.message}
            </Alert>
          ) : undefined
        }
        filterText={(a) => `${a.description} ${a.id} ${a.file}`}
        filterPlaceholder="Find an automation"
        // Choose one, then act on it from the table's header, as on every collection.
        selection="single"
        selected={picked ? [picked.file] : []}
        onSelectionChange={(keys) => {
          setPickedFile(keys[0] ?? null);
        }}
        isRowSelectable={(a) => a.id !== ''}
        actions={
          <>
            {picked ? (
              <RunNowButton
                key={picked.id}
                id={picked.id}
                revision={picked.revision ?? ''}
                name={picked.description}
                disabledReason={runReason(picked)}
              />
            ) : (
              <Button disabledReason={none}>Run now</Button>
            )}
            <Button
              disabledReason={none}
              onClick={() => {
                setDeleting(picked);
              }}
            >
              Delete
            </Button>
            <Button
              disabledReason={none ?? (picked && picked.problems.length > 0 ? 'Fix its problems first: a copy would have them too' : undefined)}
              title="Opens a copy in the editor, unsaved, under a new id"
              onClick={() => {
                setDuplicating(picked);
              }}
            >
              Duplicate
            </Button>
            <Button
              disabledReason={none}
              onClick={() => {
                setTesting(picked);
              }}
            >
              Test
            </Button>
            {picked ? (
              <a className={buttonClass('secondary')} href={`${editRoute}${encodeURIComponent(picked.id)}`}>
                Edit
              </a>
            ) : (
              <Button disabledReason={none}>Edit</Button>
            )}
          </>
        }
        preferencesKey="automations"
        defaultSort={{ id: 'name', desc: false }}
        empty={
          <EmptyState
            title="Automate something"
            action={<TemplatePicker templates={automationTemplates} hrefOf={templateHref} label="Starter templates" />}
          >
            Start from a template: it opens in the editor, filled in, and nothing runs until you save it. Or import
            files with <code>hearth config import</code>.
          </EmptyState>
        }
        columns={[
          {
            id: 'name',
            header: 'Name',
            alwaysVisible: true,
            sortingField: (a) => (a.description || a.id || a.file).toLowerCase(),
            cell: (a) => (
              <div className="auto-list-main">
                {/* Called by its name; its id is the small print. */}
                {a.id ? (
                  <a className="name" href={`${editRoute}${encodeURIComponent(a.id)}`}>
                    {a.description || a.id}
                  </a>
                ) : (
                  <span className="name">{a.description || a.file}</span>
                )}
                {a.problems.map((p) => (
                  <span key={`${String(p.line)}:${p.message}`} className="error small">
                    {p.line > 0 ? `Line ${String(p.line)}: ` : ''}
                    {p.message}
                  </span>
                ))}
              </div>
            ),
          },
          {
            id: 'id',
            header: 'Id',
            sortingField: (a) => a.id || a.file,
            cell: (a) => <span className="muted small mono">{a.id || a.file}</span>,
          },
          {
            id: 'shape',
            header: 'Triggers and actions',
            sortingField: (a) => a.triggers + a.actions,
            cell: (a) =>
              a.problems.length > 0 ? (
                <StatusIndicator type="error">Invalid</StatusIndicator>
              ) : (
                <span className="small">{shape(a)}</span>
              ),
          },
          {
            id: 'last',
            header: 'Last run',
            sortingField: (a) => Date.parse(held.get(a.id)?.since ?? last.get(a.id)?.started_at ?? '') || 0,
            cell: (a) => {
              if (!a.id) {
                return <span className="muted small">—</span>;
              }
              const h = held.get(a.id);
              if (h) {
                return (
                  <span className="auto-last-run">
                    <StatusIndicator type="pending">Waiting for approval</StatusIndicator>
                    <a className="small" href="#/approvals">
                      Review
                    </a>
                  </span>
                );
              }
              if (runs.isPending) {
                return <span className="muted small">Loading…</span>;
              }
              if (runs.isError) {
                return <span className="muted small">Unavailable</span>;
              }
              const r = last.get(a.id);
              return r ? (
                <span className="auto-last-run">
                  <StatusIndicator type={indicatorOf(r.status)}>{runStatus(r.status).label}</StatusIndicator>
                  <span className="muted small">{relativeTime(r.started_at, now)}</span>
                </span>
              ) : (
                <span className="muted small">Never run</span>
              );
            },
          },
          {
            id: 'run',
            header: 'Run by hand',
            // Only one with a "Run by hand" trigger has the button; the others run by their triggers.
            cell: (a) =>
              a.id && a.manual && a.problems.length === 0 ? (
                <RunNowButton id={a.id} revision={a.revision ?? ''} name={a.description} small />
              ) : (
                <span className="muted small">—</span>
              ),
          },
        ]}
      />
      {list.length > 0 && own === 0 ? (
        <Section
          title="Start from a template"
          description="It opens in the editor, filled in. Nothing runs until you save it."
        >
          <TemplatePicker templates={automationTemplates} hrefOf={templateHref} label="Starter templates" />
        </Section>
      ) : null}
      {testing ? (
        <TestAutomationDialog
          key={testing.id}
          id={testing.id}
          name={testing.description}
          onClose={() => {
            setTesting(undefined);
          }}
        />
      ) : null}
      {duplicating ? (
        <DuplicateAutomation
          key={duplicating.id}
          automation={duplicating}
          taken={ids}
          onDone={() => {
            setDuplicating(undefined);
          }}
        />
      ) : null}
      {deleting ? (
        <DeleteAutomationDialog
          id={deleting.id}
          name={deleting.description}
          onClose={() => {
            setDeleting(undefined);
          }}
          onDeleted={() => {
            toast(`${deleting.description || deleting.id} deleted`);
          }}
        />
      ) : null}
    </main>
  );
}
