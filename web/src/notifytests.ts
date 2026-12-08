// The last test sent to each notification channel from this browser tab, for the Notifications
// list's "Last test" column. The hub keeps no such record (a test send is audited, not stored on the
// channel), so this lasts while the tab is open. Kept apart from the components so node --test can
// check it (web/test/notifytests.test.mjs).

/** How a channel's last test ended. */
export interface TestResult {
  ok: boolean;
  /** When it ended, in ms since the epoch. */
  at: number;
  /** Why it failed, in a sentence (pluginProblem's title). */
  reason?: string;
}

let results: Readonly<Record<string, TestResult>> = {};
const listeners = new Set<() => void>();

export function subscribeTests(l: () => void): () => void {
  listeners.add(l);
  return () => {
    listeners.delete(l);
  };
}

/** The last test of every channel tested in this tab. */
export function testResults(): Readonly<Record<string, TestResult>> {
  return results;
}

/** Keeps how a channel's test ended. */
export function recordTest(channel: string, result: TestResult) {
  results = { ...results, [channel]: result };
  for (const l of listeners) {
    l();
  }
}

/** "Sent just now", "Failed 5 min ago": a test result in words, at now (ms). */
export function testWords(r: TestResult, now: number): string {
  const s = Math.max(0, Math.round((now - r.at) / 1000));
  const ago = s < 60 ? 'just now' : s < 3600 ? `${String(Math.floor(s / 60))} min ago` : `${String(Math.floor(s / 3600))} h ago`;
  return `${r.ok ? 'Sent' : 'Failed'} ${ago}`;
}
