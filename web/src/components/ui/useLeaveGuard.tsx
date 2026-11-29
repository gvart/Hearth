// Asks before unsaved work is left behind: a link to another page of the app, the browser's Back
// and Forward, and a change of address made by code (the command bar) ask "Leave with unsaved
// changes?", and closing or reloading the tab gets the browser's own question. The page may be left
// with its draft kept for this tab (the list offers to resume it), or with its changes discarded.
// A move the editor makes itself (after a save) goes through leaveTo (./leave.ts) and is never
// asked about.

import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react';
import { Modal } from '../Modal.tsx';
import { forgetOwnMove, leaveTo, takeOwnMove } from './leave.ts';

/**
 * Whether there is unsaved work: the editor's own state, or a field still being typed in
 * (marked data-pending="true"), which writes to the file only when it loses the focus.
 */
function pendingField(): boolean {
  const el = document.activeElement;
  return el instanceof HTMLElement && el.dataset.pending === 'true';
}

/**
 * Guards a page with unsaved work. Render the returned dialog; onDiscard runs before the page is
 * left with its changes discarded, to forget what would otherwise be offered back. Without it,
 * leaving keeps nothing to offer back, and the dialog does not offer to keep a draft.
 */
export function useLeaveGuard(dirty: boolean, onDiscard: () => void, keepsDraft = true): ReactNode {
  const [to, setTo] = useState<string | null>(null);
  const dirtyRef = useRef(dirty);
  const discardRef = useRef(onDiscard);
  // Before the browser paints, so a click right after an edit sees it.
  useLayoutEffect(() => {
    dirtyRef.current = dirty;
    discardRef.current = onDiscard;
  });

  useEffect(() => {
    // A move made while no page was guarded is long done.
    forgetOwnMove();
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
    // Back, Forward or code: the address has already changed. popstate comes before hashchange,
    // and the pages follow the address, not the event: the editor's address is put back (without
    // an event) before any page sees the change, and the dialog asks.
    const here = window.location.href;
    const onPop = () => {
      const next = window.location.hash;
      if (window.location.href === here || takeOwnMove(next) || !unsaved()) {
        return;
      }
      window.history.pushState(null, '', here);
      setTo(next || '#/');
    };
    window.addEventListener('beforeunload', onUnload);
    window.addEventListener('popstate', onPop);
    document.addEventListener('click', onClick, true);
    return () => {
      window.removeEventListener('beforeunload', onUnload);
      window.removeEventListener('popstate', onPop);
      document.removeEventListener('click', onClick, true);
    };
  }, []);

  if (to === null) {
    return null;
  }
  const stay = () => {
    setTo(null);
  };
  const leave = (discard: boolean) => {
    dirtyRef.current = false;
    if (discard) {
      discardRef.current();
    }
    setTo(null);
    leaveTo(to);
  };
  return (
    <Modal className="dialog" labelledBy="leave-title" onClose={stay}>
      <h2 id="leave-title">Leave with unsaved changes?</h2>
      <p>
        {keepsDraft
          ? 'Your changes are not saved. Keep them as a draft in this tab to finish later, or discard them.'
          : 'Your changes are not saved. If you leave now, they are lost.'}
      </p>
      <div className="form-actions">
        <button
          className="btn btn-danger"
          type="button"
          onClick={() => {
            leave(true);
          }}
        >
          Discard changes
        </button>
        {keepsDraft ? (
          <button
            className="btn"
            type="button"
            onClick={() => {
              leave(false);
            }}
          >
            Keep draft and leave
          </button>
        ) : null}
        <button className="btn btn-primary" type="button" onClick={stay} autoFocus>
          Keep editing
        </button>
      </div>
    </Modal>
  );
}
