import { useId, useState, type InputHTMLAttributes, type KeyboardEvent } from 'react';
import './combobox.css';

/**
 * A text input that offers suggestions as it is typed in, as a list to pick from with the mouse or
 * the arrow keys and Enter (the ARIA combobox pattern). Anything else may still be typed: the
 * suggestions only help. The list shows those that hold what is typed, or all of them while the
 * field holds one of them or nothing.
 */
export function Combobox({
  id,
  value,
  suggestions,
  onChange,
  onBlur,
  label = 'Suggestions',
  ...rest
}: {
  id: string;
  value: string;
  suggestions: string[];
  onChange: (v: string) => void;
  onBlur?: () => void;
  /** What the list is called for a screen reader. */
  label?: string;
} & Omit<InputHTMLAttributes<HTMLInputElement>, 'value' | 'onChange' | 'onBlur' | 'id' | 'list'>) {
  const [open, setOpen] = useState(false);
  const [active, setActive] = useState(-1);
  const listId = useId();
  const q = value.trim().toLowerCase();
  const shown = q === '' || suggestions.includes(value) ? suggestions : suggestions.filter((s) => s.toLowerCase().includes(q));
  const expanded = open && shown.length > 0;
  const optionId = (i: number) => `${listId}-${String(i)}`;

  const pick = (s: string) => {
    onChange(s);
    setOpen(false);
    setActive(-1);
  };

  const onKeyDown = (e: KeyboardEvent<HTMLInputElement>) => {
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault();
      if (!expanded) {
        setOpen(true);
        setActive(e.key === 'ArrowDown' ? 0 : shown.length - 1);
        return;
      }
      const by = e.key === 'ArrowDown' ? 1 : -1;
      setActive((a) => (a + by + shown.length) % shown.length);
    } else if (e.key === 'Enter' && expanded && active >= 0 && active < shown.length) {
      e.preventDefault();
      pick(shown[active] ?? value);
    } else if (e.key === 'Escape' && expanded) {
      e.preventDefault();
      e.stopPropagation();
      setOpen(false);
      setActive(-1);
    }
  };

  return (
    <div className="ui-combobox">
      <input
        {...rest}
        id={id}
        type="text"
        role="combobox"
        autoComplete="off"
        aria-autocomplete="list"
        aria-expanded={expanded}
        aria-controls={listId}
        aria-activedescendant={expanded && active >= 0 ? optionId(active) : undefined}
        value={value}
        onChange={(e) => {
          onChange(e.target.value);
          setOpen(true);
          setActive(-1);
        }}
        onClick={() => {
          setOpen(!open);
        }}
        onKeyDown={onKeyDown}
        onBlur={() => {
          setOpen(false);
          setActive(-1);
          onBlur?.();
        }}
      />
      {suggestions.length > 0 ? (
        <span className="ui-combobox-caret" aria-hidden="true" />
      ) : null}
      <ul id={listId} role="listbox" aria-label={label} className="ui-combobox-list" hidden={!expanded}>
        {shown.map((s, i) => (
          <li
            key={s}
            id={optionId(i)}
            role="option"
            aria-selected={i === active}
            className={s === value ? 'ui-combobox-option is-current' : 'ui-combobox-option'}
            // Keeps the focus in the input: the pick happens before it would blur.
            onMouseDown={(e) => {
              e.preventDefault();
            }}
            onClick={() => {
              pick(s);
            }}
          >
            {s}
          </li>
        ))}
      </ul>
    </div>
  );
}
