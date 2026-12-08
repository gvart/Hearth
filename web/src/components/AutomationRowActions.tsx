import { useEffect, useMemo, useRef, useState } from 'react';
import { useAutomation, useDryRunAutomation, type AutomationSummary } from '../api/automations.ts';
import { readAutomation, setKey } from '../automations/model.ts';
import { copyId } from '../automations/lastrun.ts';
import { AutomationTestResult } from './AutomationEditor.tsx';
import { ConfirmDialog } from './ConfirmDialog.tsx';
import { Modal } from './Modal.tsx';
import { Alert, Button } from './ui/index.tsx';
import { flash } from './ui/flashes.ts';
import { draftKey, keepDraft, readDraft } from '../editordraft.ts';

/**
 * Test from the list: asks the hub, as the editor's Test does, whether it accepts the saved file and
 * what policy decides for each action. Nothing is saved or run.
 */
export function TestAutomationDialog({ id, name, onClose }: { id: string; name?: string; onClose: () => void }) {
  const automation = useAutomation(id);
  const dryRun = useDryRunAutomation();
  const asked = useRef(false);
  const { data } = automation;
  useEffect(() => {
    if (data && !asked.current) {
      asked.current = true;
      dryRun.mutate({ id, yaml: data.yaml, revision: data.revision });
    }
  }, [data, dryRun, id]);
  const failure = automation.isError ? automation.error : dryRun.isError ? dryRun.error : undefined;
  return (
    <Modal className="dialog dialog-wide" labelledBy="auto-row-test-title" onClose={onClose}>
      <h2 id="auto-row-test-title">
        Test {name || <span className="mono">{id}</span>}
      </h2>
      {failure ? (
        <Alert type="error" header="The test failed">
          {failure.message}
        </Alert>
      ) : dryRun.data ? (
        <AutomationTestResult result={dryRun.data} placement={null} notSaved={false} />
      ) : (
        <p className="muted" role="status">
          Asking the hub…
        </p>
      )}
      <div className="form-actions">
        <Button variant="primary" onClick={onClose}>
          Close
        </Button>
      </div>
    </Modal>
  );
}

/**
 * Duplicate from the list: reads the saved file, gives it a new id and a "Copy of" name, and opens
 * it in the editor as an unsaved new automation. Nothing is saved until the admin presses Save, which
 * shows the usual plan and policy: a copy saved at once would run on the same triggers. This tab
 * keeps one unsaved new automation: one already kept is replaced only once the admin says so.
 */
export function DuplicateAutomation({
  automation,
  taken,
  onDone,
}: {
  automation: AutomationSummary;
  /** The ids already on the hub, for the copy to avoid. */
  taken: readonly string[];
  onDone: () => void;
}) {
  const source = useAutomation(automation.id);
  const started = useRef(false);
  // Whether this tab already keeps an unsaved new automation: then the admin is asked first.
  const [kept] = useState(() => readDraft(newDraftKey, '') !== null);
  const { data } = source;
  const copy = useMemo((): { yaml: string } | { error: string } | undefined => {
    if (!data) {
      return undefined;
    }
    const read = readAutomation(data.yaml);
    const name = read.ok ? read.model.description : automation.description;
    try {
      return { yaml: copyYaml(data.yaml, copyId(automation.id, taken), `Copy of ${name || automation.id}`) };
    } catch (err) {
      return { error: err instanceof Error ? err.message : String(err) };
    }
  }, [data, automation, taken]);
  useEffect(() => {
    if (!copy || started.current || (kept && 'yaml' in copy)) {
      return;
    }
    started.current = true;
    if ('error' in copy) {
      flash({ type: 'error', header: `Could not duplicate ${automation.description || automation.id}`, content: copy.error });
    } else {
      openCopy(copy.yaml);
    }
    onDone();
  }, [copy, kept, automation.id, automation.description, onDone]);
  useEffect(() => {
    if (source.isError) {
      flash({ type: 'error', header: `Could not duplicate ${automation.description || automation.id}`, content: source.error.message });
      onDone();
    }
  }, [source.isError, source.error, automation.id, automation.description, onDone]);
  if (!kept || !copy || !('yaml' in copy)) {
    return null;
  }
  const held = copy.yaml;
  return (
    <ConfirmDialog
      title="Replace your unsaved automation?"
      actionClass="safe"
      badge={null}
      confirmLabel="Replace it with the copy"
      pendingLabel="Opening…"
      pending={false}
      onConfirm={() => {
        openCopy(held);
        onDone();
      }}
      onClose={onDone}
    >
      <p>
        This tab keeps a new automation you have not saved. The copy of <span className="mono">{automation.id}</span>{' '}
        opens in its place, and that unsaved automation is lost. Cancel, then resume it from the list to save it first.
      </p>
    </ConfirmDialog>
  );
}

const newDraftKey = draftKey('automation', 'new');

/** Opens the copy in the editor as the tab's unsaved new automation. */
function openCopy(yaml: string) {
  keepDraft(newDraftKey, { yaml, revision: '' });
  window.location.hash = '#/automations/new';
}

/** The file with a new id and name. */
function copyYaml(yaml: string, id: string, description: string): string {
  return setKey(setKey(yaml, null, 'id', id), null, 'description', description);
}
