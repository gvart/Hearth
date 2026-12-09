// Layout primitives for forms and details: Form (where the actions go), Wizard (a multi-step
// create with a review), KeyValuePairs, SegmentedControl and ExpandableSection. Rules in forms.css.

import { useState, type ReactNode } from 'react';
import { Alert } from './feedback.tsx';
import { Button } from './Button.tsx';
import { stepAfter } from './logic.ts';
import { firstInvalid, stepIndex } from '../../createflow.ts';
import './forms.css';

/**
 * A form with its actions in one place, bottom right: the secondary ones (Cancel) first, the primary
 * last. error shows above the actions, as an alert.
 */
export function Form({
  onSubmit,
  children,
  actions,
  secondaryActions,
  error,
  label,
}: {
  onSubmit: () => void;
  children: ReactNode;
  /** The primary button, last. */
  actions: ReactNode;
  /** Cancel and the like, before the primary. */
  secondaryActions?: ReactNode;
  error?: ReactNode;
  label?: string;
}) {
  return (
    <form
      className="ui-form"
      aria-label={label}
      onSubmit={(e) => {
        e.preventDefault();
        onSubmit();
      }}
    >
      <div className="ui-form-fields">{children}</div>
      {error ? <Alert type="error">{error}</Alert> : null}
      <div className="ui-form-actions">
        {secondaryActions}
        {actions}
      </div>
    </form>
  );
}

export interface WizardStep {
  /** Unique among the wizard's steps (the review's title included): the open step is found by it. */
  title: string;
  description?: ReactNode;
  content: ReactNode;
  /** What the step still needs before Next goes on, shown when Next is pressed; undefined when complete. */
  invalidReason?: string;
  /**
   * Every problem of the step, when it has more than invalidReason says: the alert Next raises lists
   * them all (Cloudscape's error summary), so no field is found missing only after another is fixed.
   */
  problems?: readonly string[];
  /** Marked "optional" in the list of steps. */
  optional?: boolean;
}

/**
 * A multi-step create: a numbered list of the steps, the open step's form, and Cancel, Back, Next.
 * The last step is the review: pass what the user is about to create as review (or a function of
 * edit, which opens a step by its title, for an Edit link per section), and the primary there
 * (submitLabel) submits. Next is always live: pressed on a step with an invalidReason it stays and
 * says why (the browser's own checks are off), and onNextBlocked lets the caller show its fields' errors. The open step is kept by its
 * title, so a step that drops out of the list (one done already) never moves the user. The wizard
 * holds no data: the caller does, and submits through the same calls as a single form would.
 */
export function Wizard({
  label,
  steps,
  review,
  reviewTitle = 'Review and create',
  submitLabel = 'Create',
  submitting = false,
  error,
  onSubmit,
  onCancel,
  onStepChange,
  onNextBlocked,
}: {
  label: string;
  steps: readonly WizardStep[];
  review: ReactNode | ((edit: (title: string) => void) => ReactNode);
  reviewTitle?: string;
  submitLabel?: string;
  submitting?: boolean;
  error?: ReactNode;
  onSubmit: () => void;
  onCancel: () => void;
  onStepChange?: (index: number) => void;
  /** Next was pressed on the step of this title while it had an invalidReason. */
  onNextBlocked?: (title: string) => void;
}) {
  const titles = [...steps.map((s) => s.title), reviewTitle];
  // The open step and the furthest reached, by title; each index only places a step that is gone.
  const [open, setOpen] = useState({ title: titles[0] ?? reviewTitle, index: 0 });
  const [far, setFar] = useState({ title: titles[0] ?? reviewTitle, index: 0 });
  const [blocked, setBlocked] = useState<string>();
  const index = stepIndex(titles, open.title, open.index);
  const reached = Math.max(index, stepIndex(titles, far.title, far.index));
  const go = (to: number) => {
    const title = titles[to] ?? reviewTitle;
    setOpen({ title, index: to });
    if (to > reached) {
      setFar({ title, index: to });
    }
    setBlocked(undefined);
    onStepChange?.(to);
  };
  const edit = (title: string) => {
    const to = titles.indexOf(title);
    if (to >= 0 && !submitting) {
      go(to);
    }
  };
  const all: WizardStep[] = [...steps, { title: reviewTitle, content: typeof review === 'function' ? review(edit) : review }];
  const step = all[index];
  const last = index === all.length - 1;
  const reason = step?.invalidReason;
  return (
    <div className="ui-wizard" role="group" aria-label={label}>
      <nav className="ui-wizard-steps" aria-label={`${label} steps`}>
        <p className="ui-wizard-count muted small">
          Step {index + 1} of {all.length}
        </p>
        <ol>
          {all.map((s, i) => (
            <li key={s.title} aria-current={i === index ? 'step' : undefined} data-done={i < index || undefined}>
              {i <= reached && i !== index && !submitting ? (
                <button
                  type="button"
                  className="ui-wizard-link"
                  onClick={() => {
                    go(i);
                  }}
                >
                  <span className="ui-wizard-num">{i + 1}</span>
                  {s.title}
                </button>
              ) : (
                <span className="ui-wizard-link">
                  <span className="ui-wizard-num">{i + 1}</span>
                  {s.title}
                </span>
              )}
              {s.optional ? <span className="muted small"> (optional)</span> : null}
            </li>
          ))}
        </ol>
      </nav>
      <form
        className="ui-wizard-body"
        noValidate
        onSubmit={(e) => {
          e.preventDefault();
          if (last) {
            if (submitting) {
              return;
            }
            // A step left incomplete (reached again from the list of steps) is opened, not submitted.
            const open = firstInvalid(all.map((s) => s.invalidReason));
            const bad = all[open];
            if (bad) {
              go(open);
              setBlocked(bad.title);
              onNextBlocked?.(bad.title);
              return;
            }
            onSubmit();
          } else if (reason) {
            setBlocked(step.title);
            onNextBlocked?.(step.title);
          } else {
            go(stepAfter(index, all.length, 1));
          }
        }}
      >
        <h2>{step?.title}</h2>
        {step?.description ? <p className="muted">{step.description}</p> : null}
        <div className="ui-form-fields">{step?.content}</div>
        <div className="ui-wizard-foot">
          {reason && blocked === step.title ? <StepProblems reason={reason} problems={step.problems} /> : null}
          {error ? <Alert type="error">{error}</Alert> : null}
          <div className="ui-form-actions">
            <Button variant="ghost" onClick={onCancel} disabled={submitting}>
              Cancel
            </Button>
            {index > 0 ? (
              <Button
                disabled={submitting}
                onClick={() => {
                  go(stepAfter(index, all.length, -1));
                }}
              >
                Back
              </Button>
            ) : null}
            {last ? (
              <Button type="submit" variant="primary" disabled={submitting} aria-busy={submitting || undefined}>
                {submitting ? <span className="ui-spinner" aria-hidden="true" /> : null}
                {submitLabel}
              </Button>
            ) : (
              <Button type="submit" variant="primary">
                Next
              </Button>
            )}
          </div>
        </div>
      </form>
    </div>
  );
}

/** Why Next did not go on: the one reason, or every problem of the step as a list. */
function StepProblems({ reason, problems = [] }: { reason: string; problems?: readonly string[] }) {
  if (problems.length < 2) {
    return <Alert type="error">{problems[0] ?? reason}</Alert>;
  }
  return (
    <Alert type="error" header={`Fix ${String(problems.length)} problems to go on`}>
      <ul>
        {problems.map((p) => (
          <li key={p}>{p}</li>
        ))}
      </ul>
    </Alert>
  );
}

/** Labels and their values, in columns: the read-only counterpart of a form, for a detail page. */
export function KeyValuePairs({
  items,
  columns = 2,
  label,
}: {
  items: { label: ReactNode; value: ReactNode }[];
  columns?: 1 | 2 | 3;
  label?: string;
}) {
  return (
    <dl className="ui-kvp" data-columns={columns} aria-label={label}>
      {items.map((it, i) => (
        <div key={i} className="ui-kvp-item">
          <dt>{it.label}</dt>
          <dd>{it.value === undefined || it.value === null || it.value === '' ? <span className="muted">—</span> : it.value}</dd>
        </div>
      ))}
    </dl>
  );
}

/** A choice of one among a few, as a row of buttons: a view switch, not a form value that needs saving. */
export function SegmentedControl<V extends string>({
  label,
  options,
  value,
  onChange,
}: {
  label: string;
  options: { id: V; label: ReactNode; disabled?: boolean }[];
  value: V;
  onChange: (id: V) => void;
}) {
  return (
    <div className="range-picker" role="group" aria-label={label}>
      {options.map((o) => (
        <button
          key={o.id}
          type="button"
          className="range-option"
          aria-pressed={value === o.id}
          disabled={o.disabled}
          onClick={() => {
            onChange(o.id);
          }}
        >
          {o.label}
        </button>
      ))}
    </div>
  );
}

/** A part of a page that opens and closes, closed unless defaultExpanded: for what few need. */
export function ExpandableSection({
  header,
  defaultExpanded = false,
  children,
}: {
  header: ReactNode;
  defaultExpanded?: boolean;
  children: ReactNode;
}) {
  return (
    <details className="ui-expandable" open={defaultExpanded}>
      <summary>{header}</summary>
      <div className="ui-expandable-body">{children}</div>
    </details>
  );
}
