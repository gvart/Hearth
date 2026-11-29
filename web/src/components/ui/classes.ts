// Class names of the shared primitives, for markup that cannot use the component itself (a link
// that looks like a button).

export type ButtonVariant = 'primary' | 'secondary' | 'ghost' | 'danger';

/** The classes of a button. */
export function buttonClass(variant: ButtonVariant = 'secondary', small = false): string {
  const v = variant === 'secondary' ? '' : ` btn-${variant}`;
  return `btn${v}${small ? ' btn-small' : ''}`;
}
