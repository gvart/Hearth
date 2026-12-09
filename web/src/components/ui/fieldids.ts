// The ids a form field gives its description, error and constraint text, and the control's
// aria-describedby that reads them in that order. Kept apart so node --test can check it.

export interface FieldIds {
  hint?: string;
  error?: string;
  constraint?: string;
  /** The ids the control is described by, space separated; undefined when it has none. */
  describedBy?: string;
}

export function fieldIds(base: string, has: { hint: boolean; error: boolean; constraint: boolean }): FieldIds {
  const hint = has.hint ? `${base}-description` : undefined;
  const error = has.error ? `${base}-error` : undefined;
  const constraint = has.constraint ? `${base}-constraint` : undefined;
  const list = [hint, error, constraint].filter((x): x is string => x !== undefined);
  return { hint, error, constraint, describedBy: list.length > 0 ? list.join(' ') : undefined };
}
