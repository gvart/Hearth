import { useEffect, useRef } from 'react';
import { useAutomation, useDryRunAutomation, type AutomationSummary } from '../api/automations.ts';
import { readAutomation, setKey } from '../automations/model.ts';
import { copyId } from '../automations/lastrun.ts';
import { AutomationTestResult } from './AutomationEditor.tsx';
import { Modal } from './Modal.tsx';
import { Alert, Button } from './ui/index.tsx';
import { flash } from './ui/flashes.ts';
import { draftKey, keepDraft } from '../editordraft.ts';

/**
 * Test from the list: asks the hub, as the editor's Test does, whether it accepts the saved file and
 * what policy decides for each action. Nothing is saved or run.
 */
export function TestAutomationDialog({ id, onClose }: { id: string; onClose: () => void }) {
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
        Test <span className="mono">{id}</span>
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
 * shows the usual plan and policy: a copy saved at once would run on the same triggers.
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
  const { data } = source;
  useEffect(() => {
    if (!data || started.current) {
      return;
    }
    started.current = true;
    const read = readAutomation(data.yaml);
    const name = read.ok ? read.model.description : automation.description;
    try {
      const yaml = copyYaml(data.yaml, copyId(automation.id, taken), `Copy of ${name || automation.id}`);
      keepDraft(draftKey('automation', 'new'), { yaml, revision: '' });
      onDone();
      window.location.hash = '#/automations/new';
    } catch (err) {
      flash({ type: 'error', header: `Could not duplicate ${automation.id}`, content: err instanceof Error ? err.message : String(err) });
      onDone();
    }
  }, [data, automation, taken, onDone]);
  useEffect(() => {
    if (source.isError) {
      flash({ type: 'error', header: `Could not duplicate ${automation.id}`, content: source.error.message });
      onDone();
    }
  }, [source.isError, source.error, automation.id, onDone]);
  return null;
}

/** The file with a new id and name. */
function copyYaml(yaml: string, id: string, description: string): string {
  return setKey(setKey(yaml, null, 'id', id), null, 'description', description);
}
