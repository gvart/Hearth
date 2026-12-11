import { useRef, useState, type ReactNode } from 'react';
import { placeTooltip } from './TooltipPlace.ts';
import './Tooltip.css';

/**
 * Text shown on hover and focus of its children, as role="tooltip" with the given id (point the
 * child's aria-describedby at it). It is fixed to the viewport and placed when shown, so neither a
 * scrolling table nor the window's edge cuts it off.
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
  const tip = useRef<HTMLSpanElement>(null);
  const [pos, setPos] = useState<{ left: number; top: number }>();
  const place = (e: { currentTarget: HTMLElement }) => {
    const el = tip.current;
    if (!el) {
      return;
    }
    const anchor = e.currentTarget.getBoundingClientRect();
    setPos(
      placeTooltip(anchor, { width: el.offsetWidth, height: el.offsetHeight }, { width: window.innerWidth, height: window.innerHeight }),
    );
  };
  return (
    <span className={className ? `ui-tooltip-wrap ${className}` : 'ui-tooltip-wrap'} onMouseEnter={place} onFocus={place}>
      {children}
      <span ref={tip} id={id} role="tooltip" className="ui-tooltip" style={pos}>
        {text}
      </span>
    </span>
  );
}
