// Run now: when an automation can be run by hand, and what a refusal says.

export interface RunNowState {
  /** It has been saved: a new automation in the editor has not. */
  saved: boolean;
  /** The editor holds changes not saved yet. */
  dirty?: boolean;
  /** A save, a test or a run is under way. */
  busy?: boolean;
  /** The hub cannot load it. */
  invalid?: boolean;
  /** It has a manual ("Run by hand") trigger; undefined while not known. */
  manual: boolean | undefined;
}

/** Why Run now is off, or undefined when it may be pressed. A run uses the automation as saved. */
export function runNowBlockedReason(s: RunNowState): string | undefined {
  if (!s.saved) {
    return 'Save it first: a run uses the saved automation.';
  }
  if (s.busy) {
    return 'Wait for the save, the test or the run to finish.';
  }
  if (s.invalid) {
    return 'Fix its problems first: the hub cannot load it.';
  }
  if (s.dirty) {
    return 'Save your changes first: a run uses the saved automation.';
  }
  if (s.manual === false) {
    return 'Add a "Run by hand" trigger and save to run it now.';
  }
  return undefined;
}

/** What a refused run says, as a sentence: the hub's message starts lower case. */
export function runRefusal(message: string): string {
  const m = message.trim();
  return m === '' ? 'The run did not start.' : `${m.charAt(0).toUpperCase()}${m.slice(1)}${/[.!?]$/.test(m) ? '' : '.'}`;
}
