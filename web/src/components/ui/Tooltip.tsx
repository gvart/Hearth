import { useEffect, useRef, useState, type ReactNode } from 'react';
import { placeTooltip } from './TooltipPlace.ts';
import './Tooltip.css';

/**
 * Text shown on hover and focus of its children, as role="tooltip" with the given id (point the
 * child's aria-describedby at it). It is fixed to the viewport and placed when shown, so neither a
 * scrolling table nor the window's edge cuts it off; a scroll or a resize hides it, as it would no
 * longer sit by its anchor.
 */
export function Tooltip({
  id,
  text,
  className,
  children,
}: {
  id: string;
  text: ReactNode;
  className?: string;
  children: ReactNode;
}) {
  const wrap = useRef<HTMLSpanElement>(null);
  const tip = useRef<HTMLSpanElement>(null);
  const hovered = useRef(false);
  const focused = useRef(false);
  const [pos, setPos] = useState<{ left: number; top: number }>();

  const show = () => {
    const anchor = wrap.current;
    const el = tip.current;
    if (!anchor || !el) {
      return;
    }
    // Measured while still hidden: it is laid out, only not painted.
    setPos(
      placeTooltip(
        anchor.getBoundingClientRect(),
        { width: el.offsetWidth, height: el.offsetHeight },
        { width: window.innerWidth, height: window.innerHeight },
      ),
    );
  };
  const hide = () => {
    if (!hovered.current && !focused.current) {
      setPos(undefined);
    }
  };

  useEffect(() => {
    if (!pos) {
      return;
    }
    const off = () => {
      setPos(undefined);
    };
    window.addEventListener('scroll', off, true);
    window.addEventListener('resize', off);
    return () => {
      window.removeEventListener('scroll', off, true);
      window.removeEventListener('resize', off);
    };
  }, [pos]);

  return (
    <span
      ref={wrap}
      className={className ? `ui-tooltip-wrap ${className}` : 'ui-tooltip-wrap'}
      onMouseEnter={() => {
        hovered.current = true;
        show();
      }}
      onMouseLeave={() => {
        hovered.current = false;
        hide();
      }}
      onFocus={() => {
        focused.current = true;
        show();
      }}
      onBlur={() => {
        focused.current = false;
        hide();
      }}
    >
      {children}
      <span ref={tip} id={id} role="tooltip" className={pos ? 'ui-tooltip ui-tooltip-shown' : 'ui-tooltip'} style={pos}>
        {text}
      </span>
    </span>
  );
}
