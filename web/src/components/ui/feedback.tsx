// Status and feedback primitives: StatusIndicator (icon and word), Alert (a message inside the
// page) and Flashbar (the page-level stack of messages that stay until dismissed). Their rules are
// in feedback.css.

import { useSyncExternalStore, type ReactNode } from 'react';
import { dismissFlash, flashes, subscribeFlashes } from './flashes.ts';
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

/**
 * The page's messages, raised with flash() from flashes.ts (a failure that must stay readable) or
 * toast() from toasts.ts (a success): each stays across pages until dismissed. Mounted once, by the
 * shell, at the top of the content. The region is always there, empty or not, so a screen reader
 * announces a message added to it.
 */
export function Flashbar() {
  const shown = useSyncExternalStore(subscribeFlashes, flashes);
  return (
    <div className="flashbar" aria-live="polite">
      {shown.map((f) => (
        <Alert
          key={f.id}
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
      ))}
    </div>
  );
}
