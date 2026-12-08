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
