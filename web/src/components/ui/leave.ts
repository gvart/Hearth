// A move an editor makes itself (after a save or a delete): the leave guard lets it through.

let ownMove: string | null = null;

/** Moves to hash without asking: the editor saved or deleted, so nothing is left behind. */
export function leaveTo(hash: string): void {
  ownMove = hash;
  window.location.hash = hash;
}

/** Whether the change of address to hash is the editor's own move; forgets it either way. */
export function takeOwnMove(hash: string): boolean {
  const own = ownMove === hash;
  ownMove = null;
  return own;
}

/** Forgets a move made while no page was guarded. */
export function forgetOwnMove(): void {
  ownMove = null;
}
