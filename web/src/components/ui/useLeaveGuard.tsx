// Asks before unsaved work is left behind: a link to another page of the app asks "Discard
// unsaved changes?", and closing or reloading the tab gets the browser's own question.
// A change of address made by code (after a save, say) is not a leave and is never asked about.

import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react';
import { Modal } from '../Modal.tsx';

/**
 * Whether there is unsaved work: the editor's own state, or a field still being typed in
 * (marked data-pending="true"), which writes to the file only when it loses the focus.
 */
function pendingField(): boolean {
  const el = document.activeElement;
  return el instanceof HTMLElement && el.dataset.pending === 'true';
}

/**
 * Guards a page with unsaved work. Render the returned dialog; onDiscard runs before the
 * page is left, to forget what would otherwise be offered back.
 */
export function useLeaveGuard(dirty: boolean, onDiscard: () => void): ReactNode {
  const [to, setTo] = useState<string | null>(null);
  const dirtyRef = useRef(dirty);
  const discardRef = useRef(onDiscard);
  // Before the browser paints, so a click right after an edit sees it.
  useLayoutEffect(() => {
    dirtyRef.current = dirty;
    discardRef.current = onDiscard;
  });

  useEffect(() => {
    const unsaved = () => dirtyRef.current || pendingField();
    const onUnload = (e: BeforeUnloadEvent) => {
      if (unsaved()) {
        e.preventDefault();
      }
    };
    const onClick = (e: MouseEvent) => {
      if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) {
        return;
      }
      const a = e.target instanceof Element ? e.target.closest('a[href]') : null;
      if (!(a instanceof HTMLAnchorElement) || a.target === '_blank' || a.closest('dialog') !== null) {
        return;
      }
      const href = a.getAttribute('href') ?? '';
      // Only a page of this app: a link out opens elsewhere or asks the browser itself.
      if (!href.startsWith('#') || href === window.location.hash || !unsaved()) {
        return;
      }
      e.preventDefault();
      setTo(href);
    };
    window.addEventListener('beforeunload', onUnload);
    document.addEventListener('click', onClick, true);
    return () => {
      window.removeEventListener('beforeunload', onUnload);
      document.removeEventListener('click', onClick, true);
    };
  }, []);

  if (to === null) {
    return null;
  }
  const stay = () => {
    setTo(null);
  };
  return (
    <Modal className="dialog" labelledBy="leave-title" onClose={stay}>
      <h2 id="leave-title">Discard unsaved changes?</h2>
      <p>Your changes are not saved. If you leave now, they are lost.</p>
      <div className="form-actions">
        <button className="btn btn-ghost" type="button" onClick={stay} autoFocus>
          Keep editing
        </button>
        <button
          className="btn btn-danger"
          type="button"
          onClick={() => {
            dirtyRef.current = false;
            discardRef.current();
            setTo(null);
            window.location.hash = to;
          }}
        >
          Discard changes
        </button>
      </div>
    </Modal>
  );
}
