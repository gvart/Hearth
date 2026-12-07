import { useEffect, useRef, useState } from 'react';
import { useAutomation, useDryRunAutomation, useSaveAutomation, type AutomationSummary } from '../api/automations.ts';
import { readAutomation, setKey } from '../automations/model.ts';
import { copyId } from '../automations/lastrun.ts';
import { AutomationTestResult } from './AutomationEditor.tsx';
import { Modal } from './Modal.tsx';
import { Alert, Button } from './ui/index.tsx';
import { flash } from './ui/flashes.ts';
import { toast } from './ui/toasts.ts';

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
 * Duplicate from the list: reads the saved file, gives it a new id and a "(copy)" name, and saves it
 * as a new automation through the same save as the editor's (admin password, policy, audit).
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
  const save = useSaveAutomation();
  const started = useRef(false);
  const { data } = source;
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    if (!data || started.current) {
      return;
    }
    started.current = true;
    const newId = copyId(automation.id, taken);
    const read = readAutomation(data.yaml);
    const name = read.ok ? read.model.description : automation.description;
    let yaml: string;
    try {
      yaml = setKey(setKey(data.yaml, null, 'id', newId), null, 'description', `${name || automation.id} (copy)`);
    } catch (err) {
      flash({ type: 'error', header: `Could not duplicate ${automation.id}`, content: err instanceof Error ? err.message : String(err) });
      setFailed(true);
      return;
    }
    save.mutate(
      { yaml, revision: '' },
      {
        onSuccess: (res) => {
          toast(`Duplicated as ${res.id}`);
          onDone();
        },
        onError: (err) => {
          flash({ type: 'error', header: `Could not duplicate ${automation.id}`, content: err.message });
          onDone();
        },
      },
    );
  }, [data, automation, taken, save, onDone]);
  useEffect(() => {
    if (source.isError) {
      flash({ type: 'error', header: `Could not duplicate ${automation.id}`, content: source.error.message });
      onDone();
    } else if (failed) {
      onDone();
    }
  }, [source.isError, source.error, failed, automation.id, onDone]);
  return null;
}
