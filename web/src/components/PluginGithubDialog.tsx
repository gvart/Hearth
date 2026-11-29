import { useState } from 'react';
import { parseRepo } from '../pluginregistry.ts';
import { ConfirmDialog } from './ConfirmDialog.tsx';
import { CustomNotice } from './PluginBits.tsx';

/**
 * Step one of installing from a GitHub release: which repo, and which tag. It only names the release; the
 * review that follows reads it from GitHub and shows the repo, tag and module hash before anything is installed.
 */
export function GithubDialog({ onReview, onClose }: { onReview: (repo: string) => void; onClose: () => void }) {
  const [url, setUrl] = useState('');
  const [tag, setTag] = useState('');
  const [error, setError] = useState<string>();
  return (
    <ConfirmDialog
      title="Install from GitHub"
      actionClass="safe"
      confirmLabel="Review the release"
      pendingLabel="Reading…"
      pending={false}
      error={error}
      onConfirm={() => {
        const r = parseRepo(url, tag);
        if ('error' in r) {
          setError(r.error);
          return;
        }
        onReview(r.repo);
      }}
      onClose={onClose}
    >
      <p>
        Reads the release from GitHub and shows what it holds. Nothing is installed until you confirm the next screen.
      </p>
      <CustomNotice>
        A plugin from a repo is Custom: no index vouches for it. The release must hold <code>hearth-plugin.yaml</code>{' '}
        and the WASM module it names.
      </CustomNotice>
      <label className="field">
        Repository
        <input
          type="text"
          className="mono"
          placeholder="github.com/acme/hearth-lamp"
          value={url}
          onChange={(e) => {
            setUrl(e.target.value);
            setError(undefined);
          }}
        />
      </label>
      <label className="field">
        Tag
        <input
          type="text"
          className="mono"
          placeholder="v1.2.0 (empty: the latest release)"
          value={tag}
          onChange={(e) => {
            setTag(e.target.value);
            setError(undefined);
          }}
        />
      </label>
    </ConfirmDialog>
  );
}
