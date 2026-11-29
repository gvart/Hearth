// The unsaved text of an editor (automation or runbook), kept in this tab's sessionStorage as it
// changes, so a reload or a slip of the back button loses nothing: the editor opened again offers
// it back. Gone once saved or discarded. Apart from the components so node --test can check it
// (web/test/editordraft.test.mjs).

/** What is kept: the file as typed, and the revision of the saved file it started from. */
export interface EditorDraft {
  yaml: string;
  revision: string;
}

/** Minimal Storage, so tests can pass their own. */
export interface DraftStorage {
  getItem(k: string): string | null;
  setItem(k: string, v: string): void;
  removeItem(k: string): void;
}

function store(s?: DraftStorage): DraftStorage | null {
  if (s) {
    return s;
  }
  try {
    return window.sessionStorage;
  } catch {
    return null;
  }
}

/** The key of one editor's draft: its kind, and the file or the template it opened. */
export function draftKey(kind: 'automation' | 'runbook', name: string): string {
  return `hearth.editor.${kind}.${name}`;
}

/** Keeps the draft; false when the browser keeps nothing (private mode, storage full). */
export function keepDraft(key: string, d: EditorDraft, s?: DraftStorage): boolean {
  const st = store(s);
  if (!st) {
    return false;
  }
  try {
    st.setItem(key, JSON.stringify({ yaml: d.yaml, revision: d.revision }));
    return true;
  } catch {
    return false;
  }
}

/** The draft kept under key, when it differs from what the editor opens with. */
export function readDraft(key: string, opened: string, s?: DraftStorage): EditorDraft | null {
  const st = store(s);
  if (!st) {
    return null;
  }
  try {
    const raw = st.getItem(key);
    if (!raw) {
      return null;
    }
    const d = JSON.parse(raw) as Partial<EditorDraft>;
    if (typeof d.yaml !== 'string' || d.yaml === '' || d.yaml === opened) {
      return null;
    }
    return { yaml: d.yaml, revision: typeof d.revision === 'string' ? d.revision : '' };
  } catch {
    return null;
  }
}

/** Forgets the draft: saved, or discarded. */
export function dropDraft(key: string, s?: DraftStorage): void {
  try {
    store(s)?.removeItem(key);
  } catch {
    // Nothing to forget.
  }
}
