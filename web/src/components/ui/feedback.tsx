// Status and feedback primitives: StatusIndicator (icon and word), Alert (a message inside the
// page) and Flashbar (the page-level stack of messages: failures stay until dismissed, successes
// go by themselves). Their rules are in feedback.css.

import { useEffect, useState, useSyncExternalStore, type ReactNode } from 'react';
import { dismissFlash, flashes, inScope, pageOpened, samePage, subscribeFlashes, type FlashItem } from './flashes.ts';
import { buttonClass } from './classes.ts';
import { pointsHere, stackFlashes, stackSummary } from './flashstack.ts';
import { Icon, type IconName } from './Icon.tsx';
import './feedback.css';
import './flashstack.css';

export type StatusType = 'success' | 'error' | 'warning' | 'info' | 'stopped' | 'pending' | 'in-progress';

const statusIcon: Record<StatusType, IconName> = {
  success: 'success',
  error: 'error',
  warning: 'warning',
  info: 'info',
  stopped: 'stopped',
  pending: 'pending',
  'in-progress': 'progress',
};

/**
 * A state as an icon and a word, always both: colour only adds to them. Use it for every status in a
 * table, a header or a list.
 */
export function StatusIndicator({ type, children }: { type: StatusType; children: ReactNode }) {
  return (
    <span className={`status status-${type}`}>
      <Icon name={statusIcon[type]} size={16} />
      <span>{children}</span>
    </span>
  );
}

export type AlertType = 'info' | 'success' | 'warning' | 'error' | 'in-progress';

/**
 * A message that stays in the page, where it applies: what went wrong, what to know first. An error
 * is announced at once, the rest politely. in-progress is something under way: an info message
 * whose icon turns. action is one button at the end (Retry); onDismiss adds a close button.
 */
export function Alert({
  type = 'info',
  header,
  action,
  onDismiss,
  children,
}: {
  type?: AlertType;
  header?: ReactNode;
  action?: ReactNode;
  onDismiss?: () => void;
  children?: ReactNode;
}) {
  return (
    <div className={`alert alert-${type === 'in-progress' ? 'info' : type}`} role={type === 'error' ? 'alert' : 'status'}>
      {type === 'in-progress' ? (
        <span className="status-in-progress">
          <Icon name="progress" size={20} />
        </span>
      ) : (
        <Icon name={type} size={20} />
      )}
      <div className="alert-body">
        {header ? <p className="alert-header">{header}</p> : null}
        {children ? <div className="alert-text">{children}</div> : null}
      </div>
      {action ? <div className="alert-action">{action}</div> : null}
      {onDismiss ? (
        <button type="button" className="btn btn-ghost icon-btn" aria-label="Dismiss" onClick={onDismiss}>
          <Icon name="close" size={16} />
        </button>
      ) : null}
    </div>
  );
}

/** How long a success raised with toast() stays, while not hovered or focused. */
const autoDismissAfter = 8000;

function Flash({ f }: { f: FlashItem }) {
  const [hovered, setHovered] = useState(false);
  const [focused, setFocused] = useState(false);
  const held = hovered || focused;
  useEffect(() => {
    if (!f.autoDismiss || held) {
      return;
    }
    const t = setTimeout(() => {
      dismissFlash(f.id);
    }, autoDismissAfter);
    return () => {
      clearTimeout(t);
    };
  }, [f.id, f.autoDismiss, held]);
  const alert = (
    <Alert
      type={f.type}
      header={f.header}
      action={f.action}
      onDismiss={
        f.dismissible === false
          ? undefined
          : () => {
              dismissFlash(f.id);
            }
      }
    >
      {f.content}
    </Alert>
  );
  if (!f.autoDismiss) {
    return alert;
  }
  // Hovered or focused, it waits: the timer starts again when the pointer and the focus leave.
  return (
    <div
      onMouseEnter={() => {
        setHovered(true);
      }}
      onMouseLeave={() => {
        setHovered(false);
      }}
      onFocus={() => {
        setFocused(true);
      }}
      onBlur={() => {
        setFocused(false);
      }}
    >
      {alert}
    </div>
  );
}

/**
 * The page's messages, raised with flash() from flashes.ts (a failure that must stay readable: until
 * dismissed) or toast() from toasts.ts (a success: it goes after a few seconds, never while hovered
 * or focused). A success or a toast goes once another page opens (one raised just before goes
 * along: a save that moves to its new address); a failure, a warning or a notice stays. One scoped
 * to some pages (a run's outcome: its automation, Automations, where it was asked) is about them:
 * elsewhere a success goes, the rest is hidden and shows again there until dismissed. A notice
 * whose one button opens the page already open is hidden there (flashstack.ts pointsHere), and
 * shows again elsewhere while it applies. Among three
 * messages or more, notices stack into the newest one and a count; "Show all" opens them. A
 * failure, a warning or a success always shows. Mounted once, by the shell, at the top of the
 * content. Each message announces itself by its own role (alert for an error, status otherwise), so
 * the container is no live region: nesting them would announce twice. A hidden message stays
 * mounted, as it was.
 */
export function Flashbar() {
  const all = useSyncExternalStore(subscribeFlashes, flashes);
  const [route, setRoute] = useState(() => window.location.hash);
  const [expanded, setExpanded] = useState(false);
  useEffect(() => {
    let last = window.location.hash;
    const onHash = () => {
      // A query alone (a tab, a filter) opens no other page: its messages stay.
      if (!samePage(last, window.location.hash)) {
        pageOpened(window.location.hash);
      }
      last = window.location.hash;
      setRoute(window.location.hash);
    };
    window.addEventListener('hashchange', onHash);
    return () => {
      window.removeEventListener('hashchange', onHash);
    };
  }, []);
  const here = all.filter((f) => inScope(f, route) && !pointsHere(f, route));
  const { shown, top } = stackFlashes(here, expanded);
  const visible = new Set(shown.map((f) => f.id));
  // Opened, the stack keeps its "Show fewer" while it would still stack.
  const stacks = stackFlashes(here, false).stacked.length > 0;
  return (
    <div className="flashbar">
      {all.map((f) => (
        <div key={f.id} className={f === top ? 'flashbar-item flashbar-stack-top' : 'flashbar-item'} hidden={!visible.has(f.id)}>
          <Flash f={f} />
        </div>
      ))}
      {stacks ? (
        <button
          type="button"
          className={`${buttonClass('ghost', true)} flashbar-toggle`}
          aria-expanded={expanded}
          onClick={() => {
            setExpanded(!expanded);
          }}
        >
          <Icon name={expanded ? 'chevron-up' : 'chevron-down'} size={16} />
          {expanded ? 'Show fewer' : `Show all (${stackSummary(here)})`}
        </button>
      ) : null}
    </div>
  );
}
