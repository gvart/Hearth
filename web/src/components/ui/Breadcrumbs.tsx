import type { Crumb } from '../../nav.ts';
import { Icon } from './Icon.tsx';

/**
 * The trail to the open page, mirroring the side navigation, the app's name first. The last crumb
 * is the page itself: not a link, marked current. The shell draws it above every page below Home.
 */
export function Breadcrumbs({ crumbs }: { crumbs: Crumb[] }) {
  if (crumbs.length === 0) {
    return null;
  }
  return (
    <nav className="breadcrumbs" aria-label="Breadcrumbs">
      <ol>
        {crumbs.map((c, i) => {
          const last = i === crumbs.length - 1;
          return (
            <li key={`${String(i)}-${c.label}`}>
              {last || c.hash === undefined ? (
                <span aria-current={last ? 'page' : undefined}>{c.label}</span>
              ) : (
                <a href={c.hash}>{c.label}</a>
              )}
              {last ? null : <Icon name="chevron-right" size={14} />}
            </li>
          );
        })}
      </ol>
    </nav>
  );
}
