// What a failed read says in its page's Alert (pageerror.ts words it). A cluster that cannot serve
// the read now links to Cluster, with the hub's raw text behind Show details.

import { clusterUnreachable, isClusterUnavailable, loadErrorText } from '../pageerror.ts';
import { ExpandableSection } from './ui/index.tsx';

export function LoadError({ error }: { error: unknown }) {
  if (!isClusterUnavailable(error)) {
    return <>{loadErrorText(error)}</>;
  }
  return (
    <>
      <p>
        {clusterUnreachable}, so this can&apos;t be read right now. See <a href="#/cluster">Cluster</a>.
      </p>
      <ExpandableSection header="Show details">
        <pre className="mono small">{error.message}</pre>
      </ExpandableSection>
    </>
  );
}
