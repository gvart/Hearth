// Status and feedback primitives: StatusIndicator (icon and word), Alert (a message inside the
// page) and Flashbar (the page-level stack of messages: failures stay until dismissed, successes
// go by themselves). Their rules are in feedback.css.

import { useEffect, useState, useSyncExternalStore, type ReactNode } from 'react';
import { dismissFlash, flashes, subscribeFlashes, type FlashItem } from './flashes.ts';
import { Icon, type IconName } from './Icon.tsx';
import './feedback.css';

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

export type AlertType = 'info' | 'success' | 'warning' | 'error';

/**
 * A message that stays in the page, where it applies: what went wrong, what to know first. An error
 * is announced at once, the rest politely. action is one button at the end (Retry); onDismiss adds
 * a close button.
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
    <div className={`alert alert-${type}`} role={type === 'error' ? 'alert' : 'status'}>
      <Icon name={type} size={20} />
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
 * or focused). Each stays across pages. Mounted once, by the
 * shell, at the top of the content. Each message announces itself by its own role (alert for an
 * error, status otherwise), so the container is no live region: nesting them would announce twice.
 */
export function Flashbar() {
  const shown = useSyncExternalStore(subscribeFlashes, flashes);
  return (
    <div className="flashbar">
      {shown.map((f) => (
        <Flash key={f.id} f={f} />
      ))}
    </div>
  );
}
