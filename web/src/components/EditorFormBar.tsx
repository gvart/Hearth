// The foot of the automation and runbook editors: Cancel, Test, why Save is off, then Save. It
// stays in reach at the bottom of the window (above the tab bar on a phone).

import type { ReactNode } from 'react';
import { Button } from './ui/index.tsx';
import './EditorFormBar.css';

export function EditorFormBar({
  label,
  cancelHref,
  onTest,
  testTitle,
  testReason,
  testing,
  note,
  onSave,
  saveReason,
  saving,
}: {
  /** What the group is called to a screen reader, such as "Save, test or leave this runbook". */
  label: string;
  cancelHref: string;
  onTest: () => void;
  /** What Test does, on hover. */
  testTitle: string;
  testReason?: string;
  testing: boolean;
  /** Why Save is off, or a warning about it, before the Save button. */
  note?: ReactNode;
  onSave: () => void;
  saveReason?: string;
  saving: boolean;
}) {
  return (
    <div className="editor-formbar" role="group" aria-label={label}>
      <a className="btn btn-ghost" href={cancelHref}>
        Cancel
      </a>
      <Button disabledReason={testReason} title={testTitle} onClick={onTest}>
        {testing ? 'Testing…' : 'Test'}
      </Button>
      {note ? <span className="muted small formbar-why">{note}</span> : null}
      <Button variant="primary" disabledReason={saveReason} onClick={onSave}>
        {saving ? 'Saving…' : 'Save'}
      </Button>
    </div>
  );
}
