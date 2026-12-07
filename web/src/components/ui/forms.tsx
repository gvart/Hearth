// Layout primitives for forms and details: Form (where the actions go), Wizard (a multi-step
// create with a review), KeyValuePairs, SegmentedControl and ExpandableSection. Rules in forms.css.

import { useState, type ReactNode } from 'react';
import { Alert } from './feedback.tsx';
import { Button } from './Button.tsx';
import { stepAfter } from './logic.ts';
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
  title: string;
  description?: ReactNode;
  content: ReactNode;
  /** Why Next is disabled while this step is not complete; undefined when it is. */
  invalidReason?: string;
  /** Marked "optional" in the list of steps. */
  optional?: boolean;
}

/**
 * A multi-step create: a numbered list of the steps, the open step's form, and Cancel, Back, Next.
 * The last step is the review: pass what the user is about to create as review, and the primary
 * there (submitLabel) submits. What a step needs before Next goes in invalidReason. The wizard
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
}: {
  label: string;
  steps: readonly WizardStep[];
  review: ReactNode;
  reviewTitle?: string;
  submitLabel?: string;
  submitting?: boolean;
  error?: ReactNode;
  onSubmit: () => void;
  onCancel: () => void;
  onStepChange?: (index: number) => void;
}) {
  const all: WizardStep[] = [...steps, { title: reviewTitle, content: review }];
  const [index, setIndex] = useState(0);
  const [reached, setReached] = useState(0);
  const step = all[index] ?? all[0];
  const last = index === all.length - 1;
  const go = (to: number) => {
    setIndex(to);
    setReached(Math.max(reached, to));
    onStepChange?.(to);
  };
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
        onSubmit={(e) => {
          e.preventDefault();
          if (last) {
            if (!submitting) {
              onSubmit();
            }
          } else if (!reason) {
            go(stepAfter(index, all.length, 1));
          }
        }}
      >
        <h2>{step?.title}</h2>
        {step?.description ? <p className="muted">{step.description}</p> : null}
        <div className="ui-form-fields">{step?.content}</div>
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
            <Button type="submit" variant="primary" disabled={submitting}>
              {submitting ? `${submitLabel}…` : submitLabel}
            </Button>
          ) : (
            <Button type="submit" variant="primary" disabledReason={reason}>
              Next
            </Button>
          )}
        </div>
      </form>
    </div>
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
          <dd>{it.value === undefined || it.value === null || it.value === '' ? <span className="muted">-</span> : it.value}</dd>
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
