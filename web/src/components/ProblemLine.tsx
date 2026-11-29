import type { Problem } from '../devicepage.ts';

/** A failure in one plain line, how to fix it under it, and the raw error behind Details. */
export function ProblemLine({ problem }: { problem: Problem }) {
  return (
    <div className="problem" role="alert">
      <p className="problem-title">{problem.title}</p>
      {problem.hint ? <p className="muted small">{problem.hint}</p> : null}
      <details>
        <summary>Details</summary>
        <pre className="mono">{problem.details}</pre>
      </details>
    </div>
  );
}
