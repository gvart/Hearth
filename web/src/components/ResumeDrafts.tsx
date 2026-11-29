import { useState } from 'react';
import { draftKey, dropDraft, listDrafts, type KeptDraft } from '../editordraft.ts';
import type { Template } from '../templates.ts';

/**
 * The unsaved drafts this tab keeps of one kind of editor, each with Resume and Discard: what was
 * left with "Keep draft and leave", or by a reload. Nothing when there are none.
 */
export function ResumeDrafts({
  kind,
  templates,
  hrefOf,
}: {
  kind: 'automation' | 'runbook';
  templates: Template[];
  /** Where a draft opens: by what its editor was opened with ("new", "new:<template>", a file or id). */
  hrefOf: (name: string) => string;
}) {
  const [drafts, setDrafts] = useState<KeptDraft[]>(() => listDrafts(kind));
  if (drafts.length === 0) {
    return null;
  }
  const titleOf = (d: KeptDraft) => {
    if (d.title) {
      return d.title;
    }
    if (d.name.startsWith('new:')) {
      return templates.find((t) => `new:${t.id}` === d.name)?.title ?? `New ${kind}`;
    }
    return d.name === 'new' ? `New ${kind}` : d.name;
  };
  return (
    <section className="drafts" aria-label="Unsaved drafts">
      {drafts.map((d) => (
        <div key={d.name} className="drafts-row" role="status">
          <span className="drafts-text">
            <strong>Unsaved draft:</strong> {titleOf(d)}
          </span>
          <span className="drafts-actions">
            <button
              type="button"
              className="btn btn-small btn-ghost"
              onClick={() => {
                dropDraft(draftKey(kind, d.name));
                setDrafts(listDrafts(kind));
              }}
            >
              Discard
            </button>
            <a className="btn btn-small" href={hrefOf(d.name)}>
              Resume
            </a>
          </span>
        </div>
      ))}
    </section>
  );
}
