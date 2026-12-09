// The shared UI primitives: small, unstyled-by-props building blocks every page draws with, so
// pages look alike. Their rules are in ui.css; several reuse the classes older markup already has
// (.page-head, .panel-card, .empty, .pill, .btn), so a page not yet moved to them looks the same.

import { Children, cloneElement, isValidElement, useEffect, useId, useRef, useState, type ReactNode } from 'react';
import { fieldIds } from './fieldids.ts';
import { Icon } from './Icon.tsx';
import { tabsOverflow } from './tablelogic.ts';
import './tabs.css';
import { Tip } from '../Tip.tsx';
import type { TipId } from '../../tips.ts';

// Everything else the shared primitives offer is imported from here too, so a page has one place to look.
export { Button } from './Button.tsx';
export { Alert, Flashbar, StatusIndicator, type AlertType, type StatusType } from './feedback.tsx';
export { ExpandableSection, Form, KeyValuePairs, SegmentedControl, Wizard, type WizardStep } from './forms.tsx';
export { Table, TableFilter, type TableColumn, type TableProps } from './Table.tsx';

/** How many primary buttons a node holds: a page header may have one. */
function primaries(node: ReactNode): number {
  let n = 0;
  Children.forEach(node, (c) => {
    if (!isValidElement<{ variant?: string; className?: string; children?: ReactNode }>(c)) {
      return;
    }
    if (c.props.variant === 'primary' || c.props.className?.split(' ').includes('btn-primary')) {
      n++;
    }
    n += primaries(c.props.children);
  });
  return n;
}

/**
 * A page's header: its title with the counter of what it lists and an Info link (info names the
 * help text in tips.ts, shown in the help panel), a line under it, and its actions on the right:
 * one primary action at most, last. The breadcrumbs above it come from the shell. A link back sits
 * above the title when the page was opened from a list; the breadcrumbs do that now, so new pages
 * leave it out.
 */
export function PageHeader({
  title,
  description,
  actions,
  back,
  titleClassName,
  counter,
  info,
}: {
  title: ReactNode;
  description?: ReactNode;
  actions?: ReactNode;
  back?: { href: string; label: string };
  titleClassName?: string;
  /** What the page lists, as a count: "(12)". */
  counter?: ReactNode;
  info?: TipId;
}) {
  if (import.meta.env.DEV && primaries(actions) > 1) {
    console.warn('PageHeader: more than one primary action; a page has one.');
  }
  return (
    <>
      {back ? (
        <a className="back-link" href={back.href}>
          ← {back.label}
        </a>
      ) : null}
      <div className="page-head">
        <div className="page-head-text">
          <h1 className={titleClassName}>
            {title}
            {counter ? <span className="page-counter">{counter}</span> : null}
            {info ? <Tip id={info} /> : null}
          </h1>
          {description ? <div className="muted page-head-lead">{description}</div> : null}
        </div>
        {actions ? <div className="page-actions">{actions}</div> : null}
      </div>
    </>
  );
}

/** A bordered block with an optional title and actions. */
export function Card({
  title,
  actions,
  children,
  className,
  labelledBy,
}: {
  title?: ReactNode;
  actions?: ReactNode;
  children: ReactNode;
  className?: string;
  labelledBy?: string;
}) {
  return (
    <section className={className ? `panel-card ${className}` : 'panel-card'} aria-labelledby={labelledBy}>
      {title || actions ? (
        <div className="panel-card-head">
          {title ? <h2 id={labelledBy}>{title}</h2> : <span />}
          {actions}
        </div>
      ) : null}
      {children}
    </section>
  );
}

/** A titled part of a page, below its header: the description under the title, the actions on the right. */
export function Section({
  title,
  description,
  actions,
  children,
  className,
}: {
  title: ReactNode;
  description?: ReactNode;
  actions?: ReactNode;
  children: ReactNode;
  className?: string;
}) {
  return (
    <section className={className ? `ui-section ${className}` : 'ui-section'}>
      <div className="section-head ui-section-head">
        <div className="ui-section-text">
          <h2>{title}</h2>
          {description ? <p className="muted small">{description}</p> : null}
        </div>
        {actions ? <div className="section-actions">{actions}</div> : null}
      </div>
      {children}
    </section>
  );
}

/** A table in a bordered box that scrolls sideways on its own when the page is narrow. */
export function DataTable({ children, className, label }: { children: ReactNode; className?: string; label?: string }) {
  return (
    <div className="table-wrap">
      <table className={className ? `devices ${className}` : 'devices'} aria-label={label}>
        {children}
      </table>
    </div>
  );
}

/** What a list shows before it has anything: what goes here, and the one action that adds it. */
export function EmptyState({ title, children, action }: { title: ReactNode; children?: ReactNode; action?: ReactNode }) {
  return (
    <div className="empty">
      <h2>{title}</h2>
      {children ? <p className="muted">{children}</p> : null}
      {action}
    </div>
  );
}

/**
 * A labelled control, after Cloudscape's form field: the label holds the field's name only, the
 * description (hint) sits under it, the control, then the error and the constraint text under the
 * control. The control (one element) gets an id for the label and aria-describedby for the
 * description, the error and the constraint, so its accessible name stays its name.
 */
export function FormField({
  label,
  hint,
  constraintText,
  error,
  children,
}: {
  label: ReactNode;
  /** What the field is for, under the label. */
  hint?: ReactNode;
  /** The rule the value must meet ("Up to 63 letters, digits and dashes"), shown always, with any error. */
  constraintText?: ReactNode;
  error?: ReactNode;
  children: ReactNode;
}) {
  const base = useId();
  const only = Children.count(children) === 1 && isValidElement<ControlProps>(children) ? children : undefined;
  const controlId = only?.props.id ?? `${base}-control`;
  const ids = fieldIds(base, { hint: hint !== undefined && hint !== null, error: Boolean(error), constraint: Boolean(constraintText) });
  const describedBy = [only?.props['aria-describedby'], ids.describedBy].filter(Boolean).join(' ') || undefined;
  return (
    <div className="field">
      {only ? (
        <label className="field-label" htmlFor={controlId}>
          {label}
        </label>
      ) : (
        <span className="field-label">{label}</span>
      )}
      {ids.hint ? (
        <span id={ids.hint} className="field-description">
          {hint}
        </span>
      ) : null}
      {only
        ? cloneElement(only, {
            id: controlId,
            'aria-describedby': describedBy,
            'aria-invalid': only.props['aria-invalid'] ?? (error ? true : undefined),
          })
        : children}
      {ids.error ? (
        <span id={ids.error} className="error" role="alert">
          {error}
        </span>
      ) : null}
      {ids.constraint ? (
        <span id={ids.constraint} className="field-constraint">
          {constraintText}
        </span>
      ) : null}
    </div>
  );
}

interface ControlProps {
  id?: string;
  'aria-describedby'?: string;
  'aria-invalid'?: boolean | 'true' | 'false';
}

/**
 * Links between the pages of one thing, the open one marked. When they do not fit (a phone), they
 * scroll sideways: the open one is scrolled into sight, and an arrow at each edge with more beyond it
 * says so and scrolls (a pointer's shortcut: the keyboard reaches every link with Tab).
 */
export function Tabs({ label, items }: { label: string; items: { href: string; label: ReactNode; current: boolean }[] }) {
  const ref = useRef<HTMLElement>(null);
  const [more, setMore] = useState({ start: false, end: false });
  const current = items.findIndex((t) => t.current);
  useEffect(() => {
    const el = ref.current;
    if (!el) {
      return;
    }
    const open = el.querySelector<HTMLElement>('[aria-current="page"]');
    if (open && (open.offsetLeft < el.scrollLeft || open.offsetLeft + open.offsetWidth > el.scrollLeft + el.clientWidth)) {
      el.scrollLeft = open.offsetLeft - (el.clientWidth - open.offsetWidth) / 2;
    }
    const update = () => {
      setMore(tabsOverflow(el.scrollLeft, el.clientWidth, el.scrollWidth));
    };
    update();
    el.addEventListener('scroll', update, { passive: true });
    const seen = new ResizeObserver(update);
    seen.observe(el);
    return () => {
      el.removeEventListener('scroll', update);
      seen.disconnect();
    };
  }, [current, items.length]);
  const scroll = (dir: 1 | -1) => {
    const el = ref.current;
    el?.scrollBy({ left: dir * el.clientWidth * 0.6, behavior: 'smooth' });
  };
  return (
    <div className="ui-tabs-scroll" data-more-start={more.start || undefined} data-more-end={more.end || undefined}>
      <nav ref={ref} className="ui-tabs" aria-label={label}>
        {items.map((t) => (
          <a key={t.href} href={t.href} aria-current={t.current ? 'page' : undefined}>
            {t.label}
          </a>
        ))}
      </nav>
      {more.start ? (
        <button
          type="button"
          className="ui-tabs-more ui-tabs-more-start"
          tabIndex={-1}
          aria-hidden="true"
          onClick={() => {
            scroll(-1);
          }}
        >
          <Icon name="chevron-left" size={16} />
        </button>
      ) : null}
      {more.end ? (
        <button
          type="button"
          className="ui-tabs-more ui-tabs-more-end"
          tabIndex={-1}
          aria-hidden="true"
          onClick={() => {
            scroll(1);
          }}
        >
          <Icon name="chevron-right" size={16} />
        </button>
      ) : null}
    </div>
  );
}

export type Tone = 'neutral' | 'ok' | 'warn' | 'danger' | 'accent';

const toneClass: Record<Tone, string> = {
  neutral: 'pill-muted',
  ok: 'pill-ok',
  warn: 'pill-warn',
  danger: 'pill-bad',
  accent: 'pill-accent',
};

/** A short state word in a tinted pill. Colour is never alone: the word says it. */
export function Badge({ tone = 'neutral', children }: { tone?: Tone; children: ReactNode }) {
  return <span className={`pill ${toneClass[tone]}`}>{children}</span>;
}

/** Actions that remove or reset something, kept apart from the routine ones, at the end of a page. */
export function DangerZone({ title = 'Danger zone', children }: { title?: ReactNode; children: ReactNode }) {
  return (
    <section className="danger-zone" aria-label={typeof title === 'string' ? title : 'Danger zone'}>
      <h2>{title}</h2>
      {children}
    </section>
  );
}

/** One danger-zone action: what it does on the left, its button on the right. */
export function DangerRow({ title, children, action }: { title: ReactNode; children?: ReactNode; action: ReactNode }) {
  return (
    <div className="danger-row">
      <div>
        <p className="danger-row-title">{title}</p>
        {children ? <p className="muted small">{children}</p> : null}
      </div>
      {action}
    </div>
  );
}

/** A one-line message across the top of the page, with its actions at the end of the line. */
export function Banner({
  tone = 'neutral',
  children,
  actions,
  label,
}: {
  tone?: Tone;
  children: ReactNode;
  actions?: ReactNode;
  label: string;
}) {
  return (
    <aside className={`banner banner-${tone}`} aria-label={label}>
      <div className="banner-text">{children}</div>
      {actions ? <div className="banner-actions">{actions}</div> : null}
    </aside>
  );
}
