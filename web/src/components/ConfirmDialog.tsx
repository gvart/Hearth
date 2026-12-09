import { classHint, classLabel } from '../actionclass.ts';
import { useState, type ReactNode } from 'react';
import { confirmButtonVariant, focusStartsOnCancel, wordToType } from './confirmword.ts';
import { DialogClose, Modal } from './Modal.tsx';
import { Button } from './ui/Button.tsx';
import { confirmMatches } from './ui/logic.ts';

interface Props {
  title: string;
  /** The action's policy class, shown as a pill. */
  actionClass: 'safe' | 'dangerous';
  /** What the action does, in plain words. */
  children: ReactNode;
  confirmLabel: string;
  pendingLabel: string;
  pending: boolean;
  error?: string;
  /** Shown instead of the form once the action is done. */
  done?: ReactNode;
  /** The admin password is asked for next. */
  asksPassword?: boolean;
  /** The action cannot be confirmed yet, such as while what it does is reviewed. */
  confirmDisabled?: boolean;
  /**
   * Shown in place of the class pill, when the dialog rates what it does another way (a plugin's
   * risk): one label, never two. null shows none.
   */
  badge?: ReactNode;
  /**
   * For an action that cannot be undone: the primary stays disabled, saying why, until the viewer
   * types the word, in any case: the name of what it removes when it has one (a device, token,
   * channel, file), else true, which asks for "confirm"; so does an empty name. This is asked on
   * top of the admin password, never instead of it.
   */
  typeToConfirm?: boolean | string;
  /**
   * The confirm button's look: red for a dangerous class, primary otherwise, unless a routine change
   * of a dangerous class (a plugin connection's Save) asks for primary. The focus still starts on
   * Cancel for a dangerous class.
   */
  confirmVariant?: 'primary' | 'danger';
  onConfirm: () => void;
  onClose: () => void;
}

/** Confirms an action of the web UI before it is sent, and shows how it ended. */
export function ConfirmDialog({
  title,
  actionClass,
  children,
  confirmLabel,
  pendingLabel,
  pending,
  error,
  done,
  asksPassword,
  confirmDisabled,
  badge,
  typeToConfirm,
  confirmVariant,
  onConfirm,
  onClose,
}: Props) {
  const word = wordToType(typeToConfirm);
  const [typed, setTyped] = useState('');
  const unconfirmed = word !== undefined && !confirmMatches(typed, word);
  // Where the focus starts without a word to type or a field in children: the confirm button of a
  // safe action that can be confirmed now, else Cancel; never a dangerous action's own button.
  const startOnCancel = focusStartsOnCancel(word, actionClass, confirmDisabled);
  return (
    <Modal className="dialog" labelledBy="confirm-title" onClose={onClose}>
      <header className="dialog-head">
        <h2 id="confirm-title">{title}</h2>
        <DialogClose onClose={onClose} />
      </header>
      {done ? (
        <>
          <div className="ok-box" role="status">
            {done}
          </div>
          <div className="form-actions">
            {/* autoFocus: this view replaces the form while the dialog is open, so React focuses it on
                mount. data-autofocus: when the dialog opens already done, Modal's initialFocus picks it
                (React's autoFocus runs before showModal and is lost). */}
            <button className="btn btn-primary" type="button" onClick={onClose} autoFocus data-autofocus>
              Close
            </button>
          </div>
        </>
      ) : (
        <form
          className="form"
          onSubmit={(e) => {
            e.preventDefault();
            if (unconfirmed) {
              return;
            }
            onConfirm();
          }}
        >
          <section className="plan" aria-label="What this does">
            <div className="plan-head">
              <span className="muted small">What this does</span>
              {badge !== undefined ? (
                badge
              ) : (
                <span className={`pill ${actionClass === 'dangerous' ? 'pill-bad' : 'pill-ok'}`} title={classHint(actionClass)}>
                  {classLabel(actionClass)}
                </span>
              )}
            </div>
            {children}
          </section>
          {word !== undefined ? (
            <label className="field">
              <span className="field-label">
                Type <strong>{word}</strong> to confirm
              </span>
              <input
                type="text"
                value={typed}
                data-autofocus
                autoComplete="off"
                autoCapitalize="off"
                spellCheck={false}
                onChange={(e) => {
                  setTyped(e.target.value);
                }}
              />
            </label>
          ) : null}
          {asksPassword ? (
            <p className="muted small">You will be asked for the admin password, unless you entered it in the last few minutes.</p>
          ) : null}
          {error ? (
            <div className="error-box" role="alert">
              {error}
            </div>
          ) : null}
          {pending ? (
            <p className="muted small" role="status">
              Waiting for an answer. If policy holds this action, approve it on the Approvals page.
            </p>
          ) : null}
          <div className="form-actions">
            <button className="btn btn-ghost" type="button" onClick={onClose} data-focus-fallback={startOnCancel || undefined}>
              Cancel
            </button>
            <Button
              variant={confirmButtonVariant(actionClass, confirmVariant)}
              type="submit"
              disabled={pending || confirmDisabled}
              data-focus-fallback={word === undefined && !startOnCancel ? true : undefined}
              disabledReason={unconfirmed && !pending ? `Type "${word}" to confirm.` : undefined}
            >
              {pending ? pendingLabel : confirmLabel}
            </Button>
          </div>
        </form>
      )}
    </Modal>
  );
}
