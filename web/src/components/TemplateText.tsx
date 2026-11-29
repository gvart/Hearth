import { useImperativeHandle, useLayoutEffect, useRef, type ClipboardEvent, type KeyboardEvent, type Ref } from 'react';
import { readableParts } from '../automations/placeholders.ts';

/** What the field it is in can do with it: put a field where the caret was, and focus it. */
export interface TemplateTextHandle {
  /** Puts the template where the caret was, and returns the text with it. */
  insert: (template: string) => string;
}

type Triggers = { type: string; batch?: boolean }[];

/** A caret anchor between chips and at the end: never part of the text. */
const anchor = '​';

/** The text the editable element holds, each chip as the template it stands for. */
function textOf(node: Node): string {
  let out = '';
  node.childNodes.forEach((n, i) => {
    if (n.nodeType === Node.TEXT_NODE) {
      out += (n.nodeValue ?? '').replaceAll(anchor, '');
    } else if (n instanceof HTMLElement) {
      if (n.dataset.template !== undefined) {
        out += n.dataset.template;
      } else if (n.tagName === 'BR') {
        out += '\n';
      } else {
        // A line the browser wrapped in its own element.
        out += (i > 0 && /^(DIV|P)$/.test(n.tagName) ? '\n' : '') + textOf(n);
      }
    }
  });
  return out;
}

/** A field of what started the run, as a chip that is one character to the caret. */
function chip(label: string, template: string): HTMLSpanElement {
  const el = document.createElement('span');
  el.className = 'auto-chip token-chip';
  el.contentEditable = 'false';
  el.dataset.template = template;
  el.textContent = label;
  // An expression other than a plain field says what it is on hover: it is kept as written.
  if (!/^\{\{-?\s*\.Trigger\.\w+\s*-?\}\}$/.test(template)) {
    el.title = `${template} (change it in the YAML view)`;
  }
  return el;
}

function render(el: HTMLElement, text: string, triggers: Triggers) {
  el.replaceChildren();
  for (const p of readableParts(text, triggers)) {
    el.append('template' in p ? chip(p.field, p.template) : document.createTextNode(p.text));
  }
  // The caret can sit after a chip at the end only on some text.
  if (el.lastChild instanceof HTMLElement) {
    el.append(anchor);
  }
}

/** Puts node where the selection is in el (at its end if it is elsewhere), the caret after it. */
function insertNode(el: HTMLElement, node: Node, saved: Range | null) {
  const sel = window.getSelection();
  let range = saved ?? (sel && sel.rangeCount > 0 ? sel.getRangeAt(0) : null);
  if (!range || !el.contains(range.commonAncestorContainer)) {
    range = document.createRange();
    range.selectNodeContents(el);
    range.collapse(false);
  }
  range.deleteContents();
  range.insertNode(node);
  range.setStartAfter(node);
  range.collapse(true);
  sel?.removeAllRanges();
  sel?.addRange(range);
}

/**
 * The text of a notification or a log line with the fields of what started the run shown as
 * chips: {{ .Trigger.Name }} reads "Device name", and no template syntax shows. Typing works as in
 * any input; Insert field puts a chip at the caret, Backspace removes one. The text it reports is
 * the file's, byte for byte: an expression it does not name is a chip kept exactly as written.
 */
export function TemplateText({
  id,
  labelId,
  value,
  triggers,
  multiline,
  invalid,
  describedBy,
  pending,
  handle,
  onChange,
  onBlur,
}: {
  id: string;
  labelId: string;
  value: string;
  triggers: Triggers;
  multiline: boolean;
  invalid: boolean;
  describedBy?: string;
  pending: boolean;
  handle: Ref<TemplateTextHandle>;
  onChange: (text: string) => void;
  onBlur: () => void;
}) {
  const el = useRef<HTMLDivElement>(null);
  // Where the caret was as the field lost the focus (to the Insert field menu).
  const caret = useRef<Range | null>(null);
  const key = triggers.map((t) => `${t.type}${t.batch ? '+' : ''}`).join(',');

  // Drawn from the text when it changes from outside: typing keeps its own nodes and caret.
  useLayoutEffect(() => {
    const div = el.current;
    if (div && textOf(div) !== value) {
      render(div, value, triggers);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps -- triggers by their key
  }, [value, key]);

  const changed = () => {
    if (el.current) {
      onChange(textOf(el.current));
    }
  };

  useImperativeHandle(
    handle,
    () => ({
      insert: (template) => {
        const div = el.current;
        if (!div) {
          return value;
        }
        const first = readableParts(template, triggers)[0];
        div.focus();
        insertNode(div, chip(first && 'field' in first ? first.field : template, template), caret.current);
        caret.current = null;
        return textOf(div);
      },
    }),
  );

  const onKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {
    if (e.key === 'Enter') {
      e.preventDefault();
      if (multiline && el.current) {
        const br = document.createTextNode('\n');
        insertNode(el.current, br, null);
        // A line break at the very end shows only with something after it.
        if (br.nextSibling === null) {
          br.after(anchor);
        }
        changed();
      }
    }
  };

  const onPaste = (e: ClipboardEvent<HTMLDivElement>) => {
    e.preventDefault();
    const text = e.clipboardData.getData('text/plain');
    if (el.current && text) {
      insertNode(el.current, document.createTextNode(multiline ? text : text.replace(/\s*\n\s*/g, ' ')), null);
      changed();
    }
  };

  return (
    <div
      ref={el}
      id={id}
      className={`token-input${multiline ? ' token-input-multi' : ''}`}
      role="textbox"
      tabIndex={0}
      contentEditable
      suppressContentEditableWarning
      spellCheck
      aria-multiline={multiline}
      aria-labelledby={labelId}
      aria-describedby={describedBy}
      aria-invalid={invalid}
      data-pending={pending ? 'true' : undefined}
      onInput={changed}
      onKeyDown={onKeyDown}
      onPaste={onPaste}
      onDrop={(e) => {
        e.preventDefault();
      }}
      onBlur={() => {
        const sel = window.getSelection();
        const r = sel && sel.rangeCount > 0 ? sel.getRangeAt(0) : null;
        caret.current = r && el.current?.contains(r.commonAncestorContainer) ? r.cloneRange() : null;
        // A field typed out as a template becomes its chip.
        const div = el.current;
        if (div && [...div.childNodes].some((n) => n.nodeType === Node.TEXT_NODE && (n.nodeValue ?? '').includes('{{'))) {
          render(div, textOf(div), triggers);
          caret.current = null;
        }
        onBlur();
      }}
    />
  );
}
