// A side panel: slides in from the right on a wide screen, up from the bottom on a phone. A native
// modal <dialog>, so the browser handles focus, Escape and the backdrop; its rules are in sheet.css.

import { useEffect, useId, useRef, type ReactNode } from 'react';
import './sheet.css';

/** A titled panel over the page, with its actions at the bottom, closed by Escape, ✕ or the backdrop. */
export function Sheet({
  title,
  description,
  children,
  footer,
  onClose,
}: {
  title: ReactNode;
  description?: ReactNode;
  children: ReactNode;
  footer?: ReactNode;
  onClose: () => void;
}) {
  const ref = useRef<HTMLDialogElement>(null);
  const titleId = useId();

  useEffect(() => {
    const d = ref.current;
    if (d && !d.open) {
      d.showModal();
    }
    return () => d?.close();
  }, []);

  return (
    <dialog
      ref={ref}
      className="sheet"
      aria-labelledby={titleId}
      onClose={() => {
        // A close the remount of a development build queued finds the sheet open again: not a close.
        if (!ref.current?.open) {
          onClose();
        }
      }}
      onClick={(e) => {
        // A click on the dialog element itself (not its content) is the backdrop.
        if (e.target === e.currentTarget) {
          ref.current?.close();
        }
      }}
    >
      <div className="sheet-body">
        <header className="sheet-head">
          <div>
            <h2 id={titleId}>{title}</h2>
            {description ? <p className="muted small">{description}</p> : null}
          </div>
          <button
            className="btn btn-ghost icon-btn"
            type="button"
            aria-label="Close"
            onClick={() => {
              ref.current?.close();
            }}
          >
            ✕
          </button>
        </header>
        <div className="sheet-content">{children}</div>
        {footer ? <footer className="sheet-foot">{footer}</footer> : null}
      </div>
    </dialog>
  );
}
