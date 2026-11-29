// The unsaved text of an editor (automation or runbook), kept in this tab's sessionStorage as it
// changes, so a reload or a slip of the back button loses nothing: the editor opened again offers
// it back, and the list offers to resume it. Gone once saved or discarded. A template still at its
// questions keeps its answers the same way. Apart from the components so node --test can check it
// (web/test/editordraft.test.mjs).

/**
 * What is kept: the file as typed, and the revision of the saved file it started from. A
 * template still at its questions keeps the answers given so far, and no file yet.
 */
export interface EditorDraft {
  yaml: string;
  revision: string;
  answers?: Record<string, string>;
}

/** Minimal Storage, so tests can pass their own. length and key list the drafts kept. */
export interface DraftStorage {
  getItem(k: string): string | null;
  setItem(k: string, v: string): void;
  removeItem(k: string): void;
  readonly length?: number;
  key?(i: number): string | null;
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

type Kind = 'automation' | 'runbook';

const prefix = (kind: Kind) => `hearth.editor.${kind}.`;

/** The key of one editor's draft: its kind, and the file or the template it opened. */
export function draftKey(kind: Kind, name: string): string {
  return prefix(kind) + name;
}

/** Keeps the draft; false when the browser keeps nothing (private mode, storage full). */
export function keepDraft(key: string, d: EditorDraft, s?: DraftStorage): boolean {
  const st = store(s);
  if (!st) {
    return false;
  }
  try {
    const kept: EditorDraft = { yaml: d.yaml, revision: d.revision };
    if (d.answers) {
      kept.answers = d.answers;
    }
    st.setItem(key, JSON.stringify(kept));
    return true;
  } catch {
    return false;
  }
}

/** The draft kept under key as it is, a file or a template's answers: null when there is none. */
function rawDraft(key: string, st: DraftStorage): EditorDraft | null {
  try {
    const raw = st.getItem(key);
    if (!raw) {
      return null;
    }
    const d = JSON.parse(raw) as Partial<EditorDraft>;
    const answers =
      d.answers && typeof d.answers === 'object' && Object.values(d.answers).every((v) => typeof v === 'string')
        ? d.answers
        : undefined;
    if (typeof d.yaml !== 'string' || (d.yaml === '' && !answers)) {
      return null;
    }
    return { yaml: d.yaml, revision: typeof d.revision === 'string' ? d.revision : '', ...(answers ? { answers } : {}) };
  } catch {
    return null;
  }
}

/** The draft kept under key, when it differs from what the editor opens with. */
export function readDraft(key: string, opened: string, s?: DraftStorage): EditorDraft | null {
  const st = store(s);
  const d = st ? rawDraft(key, st) : null;
  if (!d || d.yaml === '' || d.yaml === opened) {
    return null;
  }
  return { yaml: d.yaml, revision: d.revision };
}

/** The answers a template's questions were given, while they are all that is kept of it. */
export function readAnswers(key: string, s?: DraftStorage): Record<string, string> | null {
  const st = store(s);
  const d = st ? rawDraft(key, st) : null;
  return d && d.yaml === '' && d.answers ? d.answers : null;
}

/** Forgets the draft: saved, or discarded. */
export function dropDraft(key: string, s?: DraftStorage): void {
  try {
    store(s)?.removeItem(key);
  } catch {
    // Nothing to forget.
  }
}

/** A draft this tab keeps, for the list to offer back. */
export interface KeptDraft {
  /** What its editor was opened with: "new", "new:<template>", or the file or id. */
  name: string;
  /** Its description line, if the file has one yet. */
  title: string;
}

/** Every draft this tab keeps of one kind of editor, by name. */
export function listDrafts(kind: Kind, s?: DraftStorage): KeptDraft[] {
  const st = store(s);
  if (!st || st.length === undefined || !st.key) {
    return [];
  }
  const out: KeptDraft[] = [];
  try {
    for (let i = 0; i < st.length; i++) {
      const key = st.key(i);
      const d = key?.startsWith(prefix(kind)) ? rawDraft(key, st) : null;
      if (!key || !d) {
        continue;
      }
      const title = /^description:[ \t]*["']?(.*?)["']?[ \t]*$/m.exec(d.yaml)?.[1] ?? '';
      out.push({ name: key.slice(prefix(kind).length), title });
    }
  } catch {
    // What was read so far.
  }
  return out.sort((a, b) => a.name.localeCompare(b.name));
}
