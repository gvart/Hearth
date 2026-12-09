// An overflow menu: a "⋯" button that opens a short list of the less common actions of a row.
// The list is drawn over the page (fixed, in document.body), so a table that scrolls sideways
// never clips it.

import { useEffect, useId, useLayoutEffect, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import { Icon } from './Icon.tsx';
import './menu.css';

export interface MenuItem {
  label: string;
  /** A second, quieter line: what the action does. */
  hint?: string;
  onSelect: () => void;
  disabled?: boolean;
  /** A destructive action (revoke, delete): red, under a divider. Keeps its own confirmation. */
  danger?: boolean;
}

/**
 * A menu button. Arrow keys move through the items, Enter or Space takes one, Escape closes and
 * gives focus back to the button; a click elsewhere, a scroll or a resize closes it too.
 */
export function Menu({ label, items }: { label: string; items: MenuItem[] }) {
  const [open, setOpen] = useState(false);
  const [pos, setPos] = useState<{ top: number; right: number } | null>(null);
  const button = useRef<HTMLButtonElement>(null);
  const list = useRef<HTMLUListElement>(null);
  const id = useId();

  const close = (focusButton: boolean) => {
    setOpen(false);
    if (focusButton) {
      button.current?.focus();
    }
  };

  // Placed under the button, its right edge on the button's; above it when there is no room below.
  useLayoutEffect(() => {
    if (!open || !button.current || !list.current) {
      return;
    }
    const b = button.current.getBoundingClientRect();
    const h = list.current.offsetHeight;
    const gap = 4;
    const below = b.bottom + gap + h <= window.innerHeight;
    setPos({
      top: below ? b.bottom + gap : Math.max(gap, b.top - gap - h),
      right: Math.max(gap, window.innerWidth - b.right),
    });
  }, [open]);

  // Once placed (and so visible), the first item takes the focus.
  useEffect(() => {
    if (open && pos) {
      list.current?.querySelector<HTMLElement>('[role="menuitem"]:not([aria-disabled="true"])')?.focus();
    }
  }, [open, pos]);

  useEffect(() => {
    if (!open) {
      return;
    }
    const onDown = (e: PointerEvent) => {
      const t = e.target as Node;
      if (!list.current?.contains(t) && !button.current?.contains(t)) {
        close(false);
      }
    };
    const onMove = () => {
      close(false);
    };
    document.addEventListener('pointerdown', onDown);
    window.addEventListener('resize', onMove);
    window.addEventListener('scroll', onMove, true);
    return () => {
      document.removeEventListener('pointerdown', onDown);
      window.removeEventListener('resize', onMove);
      window.removeEventListener('scroll', onMove, true);
    };
  }, [open]);

  const move = (step: number | 'first' | 'last') => {
    const all = [...(list.current?.querySelectorAll<HTMLElement>('[role="menuitem"]') ?? [])];
    if (all.length === 0) {
      return;
    }
    const at = all.indexOf(document.activeElement as HTMLElement);
    const next =
      step === 'first' ? 0 : step === 'last' ? all.length - 1 : (at + step + all.length) % all.length;
    all[next]?.focus();
  };

  return (
    <>
      <button
        ref={button}
        className="btn btn-ghost btn-small icon-btn ui-menu-button"
        type="button"
        aria-label={label}
        title={label}
        aria-haspopup="menu"
        aria-expanded={open}
        aria-controls={open ? id : undefined}
        onClick={() => {
          setOpen(!open);
        }}
        onKeyDown={(e) => {
          if (e.key === 'ArrowDown' && !open) {
            e.preventDefault();
            setOpen(true);
          }
        }}
      >
        <Icon name="more" size={18} />
      </button>
      {open
        ? createPortal(
            <ul
              ref={list}
              id={id}
              role="menu"
              aria-label={label}
              className="ui-menu"
              style={pos ? { top: pos.top, right: pos.right } : { visibility: 'hidden', top: 0, right: 0 }}
              onKeyDown={(e) => {
                if (e.key === 'ArrowDown') {
                  e.preventDefault();
                  move(1);
                } else if (e.key === 'ArrowUp') {
                  e.preventDefault();
                  move(-1);
                } else if (e.key === 'Home') {
                  e.preventDefault();
                  move('first');
                } else if (e.key === 'End') {
                  e.preventDefault();
                  move('last');
                } else if (e.key === 'Escape') {
                  e.preventDefault();
                  close(true);
                } else if (e.key === 'Tab') {
                  close(false);
                }
              }}
            >
              {items.map((it, i) => [
                // A destructive action stands apart from the rest, under a divider.
                it.danger && i > 0 ? <li key={`${it.label}-sep`} role="separator" className="ui-menu-divider" /> : null,
                <li
                  key={it.label}
                  role="menuitem"
                  tabIndex={-1}
                  aria-disabled={it.disabled || undefined}
                  className={it.danger ? 'ui-menu-item ui-menu-danger' : 'ui-menu-item'}
                  onClick={() => {
                    if (!it.disabled) {
                      close(true);
                      it.onSelect();
                    }
                  }}
                  onKeyDown={(e) => {
                    if ((e.key === 'Enter' || e.key === ' ') && !it.disabled) {
                      e.preventDefault();
                      close(true);
                      it.onSelect();
                    }
                  }}
                >
                  <span className="ui-menu-label">{it.label}</span>
                  {it.hint ? <span className="ui-menu-hint">{it.hint}</span> : null}
                </li>,
              ])}
            </ul>,
            document.body,
          )
        : null}
    </>
  );
}
