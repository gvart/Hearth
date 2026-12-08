import { useEffect, useRef, type ReactNode } from 'react';
import { Icon } from './ui/Icon.tsx';
import './Modal.css';

interface ModalProps {
  onClose: () => void;
  className: string;
  labelledBy: string;
  children: ReactNode;
}

/** A field the viewer can type in or pick from: not disabled. */
const fieldSelector = 'input:not([type="hidden"]):not([disabled]), select:not([disabled]), textarea:not([disabled])';

/**
 * Where the focus goes when a dialog opens: the element marked data-autofocus, else the first
 * field shown (not one inside a closed <details>), else the element marked data-focus-fallback (a
 * safe button), else the dialog itself, so a Tab reaches the first control. Never the "×", which is
 * the browser's own choice as the first focusable element, and never a destructive button.
 */
function initialFocus(d: HTMLDialogElement): HTMLElement {
  const marked = d.querySelector<HTMLElement>('[data-autofocus]');
  if (marked) {
    return marked;
  }
  for (const el of d.querySelectorAll<HTMLElement>(fieldSelector)) {
    if (el.getClientRects().length > 0) {
      return el;
    }
  }
  return d.querySelector<HTMLElement>('[data-focus-fallback]') ?? d;
}

/**
 * A native modal <dialog>, shown while mounted: the browser handles Escape and the backdrop, and
 * initialFocus says where the focus starts. Clicking the backdrop closes it too.
 */
export function Modal({ onClose, className, labelledBy, children }: ModalProps) {
  const ref = useRef<HTMLDialogElement>(null);

  useEffect(() => {
    const d = ref.current;
    if (d && !d.open) {
      d.showModal();
      const target = initialFocus(d);
      target.focus();
      // A target that cannot take the focus (disabled) leaves it on the browser's choice, the "×".
      if (document.activeElement !== target) {
        d.focus();
      }
    }
    return () => d?.close();
  }, []);

  return (
    <dialog
      ref={ref}
      className={className}
      aria-labelledby={labelledBy}
      tabIndex={-1}
      onClose={() => {
        // A close the remount of a development build queued finds the dialog open again: not a close.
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
      <div className="dialog-body">{children}</div>
    </dialog>
  );
}

/** The close button of a dialog's header (.dialog-head), aligned to its title. */
export function DialogClose({ onClose }: { onClose: () => void }) {
  return (
    <button className="btn btn-ghost icon-btn" type="button" aria-label="Close" onClick={onClose}>
      <Icon name="close" size={16} />
    </button>
  );
}
