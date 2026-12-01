// How a sensitive action meets the password prompt (api/reauth.ts): kept free of React and the
// API client, so it can be tested on its own.

export interface ReauthFlow {
  /** Ask before the first try: the action is known to need the password and none is in force. */
  ask: boolean;
  /** Shows the password prompt; rejects when it is cancelled. */
  prompt: () => Promise<void>;
  /** Whether the hub refused the action for want of the password (403 reauth_required). */
  refused: (err: unknown) => boolean;
}

/**
 * Runs fn, asking for the password first when flow.ask, and again (then once more fn) whenever the
 * hub refuses it with reauth_required: an action the client took for one that needs no password,
 * such as a plugin command whose class went up, still gets the prompt.
 */
export async function runWithReauth<T>(fn: () => Promise<T>, flow: ReauthFlow): Promise<T> {
  if (flow.ask) {
    await flow.prompt();
  }
  try {
    return await fn();
  } catch (err) {
    if (!flow.refused(err)) {
      throw err;
    }
    await flow.prompt();
    return fn();
  }
}
