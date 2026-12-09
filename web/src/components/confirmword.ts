// The word ConfirmDialog asks to be typed, apart from the component so it can be tested.

import { confirmWord } from './ui/logic.ts';

/**
 * The word to type for a typeToConfirm prop: none when it is absent or false, "confirm" for true,
 * else the name given. A name that is empty or only spaces asks for "confirm": an empty name never
 * skips the typed check.
 */
export function wordToType(typeToConfirm: boolean | string | undefined): string | undefined {
  if (typeToConfirm === undefined || typeToConfirm === false) {
    return undefined;
  }
  if (typeToConfirm === true || typeToConfirm.trim() === '') {
    return confirmWord;
  }
  return typeToConfirm;
}

/**
 * The confirm button's look: confirmVariant when given (a routine change of a dangerous class, such
 * as a plugin connection's Save, asks for primary), else red for a dangerous class, primary otherwise.
 */
export function confirmButtonVariant(actionClass: 'safe' | 'dangerous', confirmVariant?: 'primary' | 'danger'): 'primary' | 'danger' {
  return confirmVariant ?? (actionClass === 'dangerous' ? 'danger' : 'primary');
}

/**
 * Whether the focus starts on Cancel: with no word to type, for a dangerous class (whatever its
 * button looks like) or an action that cannot be confirmed yet.
 */
export function focusStartsOnCancel(word: string | undefined, actionClass: 'safe' | 'dangerous', confirmDisabled?: boolean): boolean {
  return word === undefined && (actionClass === 'dangerous' || confirmDisabled === true);
}
