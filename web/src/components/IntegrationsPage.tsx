import { useNetworkHosts } from '../api/hooks.ts';
import { usePlugins } from '../api/plugins.ts';
import { usePluginRegistry } from '../api/pluginregistry.ts';
import { usePluginViews } from '../api/pluginviews.ts';
import { pluginPlatformCards } from '../platforms.ts';
import { docsURL } from '../docs.ts';
import {
  integrationSummary,
  integrations,
  pluginIntegrations,
  stateWord,
  type Integration,
  type IntegrationState,
} from '../integrations.ts';
import './PanelsPage.css';
import './IntegrationsPage.css';
import { PageHeader } from './ui/index.tsx';

const pill: Record<IntegrationState, string> = {
  on: 'pill-ok',
  off: 'pill-muted',
  trouble: 'pill-bad',
  host: 'pill-muted',
};

/**
 * What the hub reads besides its own agents, on one page: which integrations
 * are on, what each gives, where its data shows and how it is set up. It only
 * reads what the other pages read; an integration turned on by a hub flag the
 * API does not report says so instead of guessing.
 */
export function IntegrationsPage() {
  const plugins = usePlugins();
  const hosts = useNetworkHosts();
  const views = usePluginViews();
  const registry = usePluginRegistry();
  // Integrations hub plugins provide, as cards like the built-in ones, first: they were added on purpose.
  const fromPlugins = pluginIntegrations(
    pluginPlatformCards(views.data?.plugins ?? [], plugins.data?.plugins ?? []),
    Object.fromEntries((views.data?.plugins ?? []).map((v) => [v.name, v.description])),
  );
  const builtIn = integrations({
    plugins: plugins.data?.plugins,
    hosts: hosts.data,
    available: registry.data?.available.length,
  });
  const list = [...fromPlugins, ...builtIn];
  const loading = [plugins, hosts].some((q) => q.isPending);
  const failing = list.filter((i) => i.state === 'trouble').length;

  return (
    <main className="content">
      <PageHeader
        title="All integrations"
        description={
          loading
            ? 'Reading what the hub is connected to…'
            : list.some((i) => i.state === 'on')
              ? integrationSummary(list)
              : failing > 0
                ? `${String(failing)} failing, none working`
                : 'Nothing turned on yet'
        }
      />
      <p className="muted small integrations-lead">
        Hearth adopts what you already run. The plugins, Kubernetes among them, are connected here in the UI; the others are turned on
        where the hub is started, with a flag or an environment variable.
      </p>
      <ul className="panel-list integrations">
        {list.map((i) => (
          <IntegrationCard key={i.id} integration={i} />
        ))}
      </ul>
    </main>
  );
}

function IntegrationCard({ integration: i }: { integration: Integration }) {
  return (
    <li className="panel-card">
      <div className="panel-card-head">
        <h2>{i.name}</h2>
        <span className={`pill ${pill[i.state]}`}>{stateWord[i.state]}</span>
      </div>
      <p className="muted small">{i.gives}</p>
      <p className="small">{i.detail}</p>
      <p className="small integration-links">
        {i.where ? <a href={i.where.hash}>Shown on {i.where.label}</a> : null}
        {i.setUpHash ? (
          <a href={i.setUpHash}>{i.setUpLabel ?? 'Set it up'}</a>
        ) : (
          <a href={docsURL(i.docs)} target="_blank" rel="noreferrer">
            Set it up
          </a>
        )}
      </p>
    </li>
  );
}
