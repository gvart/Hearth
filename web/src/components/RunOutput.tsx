import { ExpandableSection, StatusIndicator } from './ui/index.tsx';
import type { PluginProblem } from './pluginErrors.ts';
import './RunOutput.css';

/**
 * What a command step wrote, as its agent reported it: the last 4 KiB of stdout and stderr, credentials
 * redacted by the hub. Closed until opened, so a run with many steps stays readable.
 */
export function CommandOutput({ output, defaultExpanded, label = 'Output' }: { output?: string; defaultExpanded?: boolean; label?: string }) {
  if (!output) {
    return null;
  }
  const lines = output.split('\n').length;
  return (
    <div className="run-output">
      <ExpandableSection
        defaultExpanded={defaultExpanded}
        header={
          <>
            {label} <span className="muted small">({lines === 1 ? '1 line' : `${String(lines)} lines`})</span>
          </>
        }
      >
        {/* Focusable so that the keyboard can scroll a wide block. */}
        <pre className="run-output-text" tabIndex={0} aria-label="Command output">
          {output}
        </pre>
        <p className="muted small">The last 4 KiB the command wrote. Common credentials are hidden.</p>
      </ExpandableSection>
    </div>
  );
}

/**
 * A failure in words (stepProblem or pluginProblem): its sentence, what to do, and the raw error
 * behind Show details when the sentence is not the raw error itself.
 */
export function ProblemText({ problem, className = 'error small' }: { problem: PluginProblem; className?: string }) {
  return (
    <div>
      <span className={className}>{problem.title}</span>
      {problem.hint ? <span className="muted small"> {problem.hint}</span> : null}
      {problem.details !== problem.title ? (
        <ExpandableSection header="Show details">
          <pre className="run-output-text" tabIndex={0} aria-label="Error details">
            {problem.details}
          </pre>
        </ExpandableSection>
      ) : null}
    </div>
  );
}

/** A step policy holds for approval: it waits for a person, not for the device. */
export function HeldStatus() {
  return (
    <span className="run-held">
      <StatusIndicator type="pending">Waiting for approval</StatusIndicator>
      <a href="#/approvals">Review in Approvals</a>
    </span>
  );
}
