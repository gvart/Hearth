import { useId, type ButtonHTMLAttributes, type MouseEvent } from 'react';
import { buttonClass, type ButtonVariant } from './classes.ts';
import './forms.css';

/**
 * A button: primary for the page's one main action, danger only inside a danger zone or a confirm.
 *
 * disabledReason disables the button and says why, on hover and focus and to a screen reader
 * (aria-describedby). A disabled button always has one: a primary that is dead for no stated cause
 * is a bug. The button stays focusable, so the reason can be reached from the keyboard; a press on
 * it does nothing, and does not submit its form.
 */
export function Button({
  variant = 'secondary',
  small = false,
  className,
  type = 'button',
  disabledReason,
  onClick,
  ...rest
}: ButtonHTMLAttributes<HTMLButtonElement> & { variant?: ButtonVariant; small?: boolean; disabledReason?: string }) {
  const reasonId = useId();
  const cls = buttonClass(variant, small);
  const full = className ? `${cls} ${className}` : cls;
  if (!disabledReason) {
    return <button type={type} className={full} onClick={onClick} {...rest} />;
  }
  const block = (e: MouseEvent<HTMLButtonElement>) => {
    e.preventDefault();
  };
  return (
    <span className="btn-reason-wrap">
      <button
        type={type}
        className={`${full} btn-disabled`}
        aria-disabled="true"
        aria-describedby={reasonId}
        onClick={block}
        {...rest}
      />
      <span id={reasonId} role="tooltip" className="btn-reason">
        {disabledReason}
      </span>
    </span>
  );
}
