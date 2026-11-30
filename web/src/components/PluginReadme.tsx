// A hub plugin's README, on the About tab of its page: Markdown rendered by pluginreadme.ts's
// pipeline (sanitized, no HTML, no plugin code) with Hearth's own components for its blocks.
// Loaded only when the tab opens, and mermaid only when a README has a diagram.

import { useEffect, useId, useState, type ReactNode } from 'react';
import Markdown, { type Components } from 'react-markdown';
import { classLabel } from '../actionclass.ts';
import type { PluginReadme as Readme } from '../api/pluginviews.ts';
import { actionRequest, commandInstance, show } from '../pluginui.ts';
import { callouts, linkOf, mermaidConfig, mermaidSource, readmeCommand, readmeEntity, readmeOptions, type Callout } from '../pluginreadme.ts';
import { token, useTheme } from '../theme.ts';
import { decisionOf, keyOf, useActionRunner, type Pending, type Runner, type SectionContext } from './pluginActions.tsx';
import { Button } from './ui/index.tsx';
import './PluginReadme.css';

/** The attributes a hearth-* element carries: strings, as sanitize kept them. */
type Attrs = Record<string, unknown> & { children?: ReactNode };
const str = (v: unknown) => (typeof v === 'string' ? v : '');

export default function PluginReadme({ readme, ctx }: { readme: Readme; ctx: SectionContext }) {
  const runner = useActionRunner(ctx);
  const options = readmeOptions({ plugin: readme.plugin, digest: readme.digest, images: readme.images });
  const components = {
    a: ({ href, children }: { href?: string; children?: ReactNode }) => <ReadmeLink href={href ?? ''}>{children}</ReadmeLink>,
    img: ({ src, alt }: { src?: unknown; alt?: string }) => <img className="readme-img" src={str(src)} alt={alt ?? ''} loading="lazy" />,
    table: ({ children }: { children?: ReactNode }) => (
      <div className="readme-table">
        <table>{children}</table>
      </div>
    ),
    'hearth-callout': (p: Attrs) => <ReadmeCallout tone={str(p.tone) as Callout} title={str(p.title)}>{p.children}</ReadmeCallout>,
    'hearth-entity': (p: Attrs) => <ReadmeEntity ctx={ctx} device={str(p.device)} entity={str(p.entity)} />,
    'hearth-command': (p: Attrs) => (
      <ReadmeCommand ctx={ctx} runner={runner} name={str(p.command)} label={str(p.label)} device={str(p.device)} args={str(p.args)} />
    ),
    'hearth-mermaid': (p: Attrs) => <Mermaid source={typeof p.children === 'string' ? p.children : ''} />,
    'hearth-diagram-off': (p: Attrs) => (
      <figure className="readme-mermaid">
        <pre>
          <code>{p.children}</code>
        </pre>
        <figcaption className="muted small">
          {str(p.reason) === 'fetch'
            ? 'Not drawn: the diagram names a URL, an image or CSS that could load something from the web.'
            : `${str(p.kind) ? `Hearth does not draw ${str(p.kind)} diagrams` : 'Hearth does not draw this diagram'}: flowchart, sequence, class, state and gantt only.`}
        </figcaption>
      </figure>
    ),
    'hearth-remote-image': (p: Attrs) => <RemoteImage url={str(p.url)} alt={str(p.alt)} />,
    'hearth-missing-image': (p: Attrs) => (
      <span className="readme-missing muted small" title={str(p.reason)}>
        [{str(p.alt) || 'image'}: {str(p.reason)}]
      </span>
    ),
  } as unknown as Components;
  return (
    <article className="panel-card readme" aria-label="About this plugin">
      <Markdown {...options} components={components}>
        {readme.readme}
      </Markdown>
      {runner.dialog}
    </article>
  );
}

function ReadmeLink({ href, children }: { href: string; children?: ReactNode }) {
  const link = linkOf(href);
  switch (link.kind) {
    case 'external':
      return (
        <>
          <a href={link.href} target="_blank" rel="noopener noreferrer">
            {children}
          </a>
          <span className="readme-host muted small"> ({link.host})</span>
        </>
      );
    case 'mail':
      return <a href={link.href}>{children}</a>;
    case 'anchor':
      // The page's own hash is its route: scroll to the target instead of following it.
      return (
        <a
          href={link.href}
          onClick={(e) => {
            e.preventDefault();
            const id = decodeURIComponent(link.href.slice(1));
            (document.getElementById(id) ?? document.getElementById(`user-content-${id}`))?.scrollIntoView({ behavior: 'smooth' });
          }}
        >
          {children}
        </a>
      );
    default:
      return <span>{children}</span>;
  }
}

const calloutLabel: Record<Callout, string> = { tip: 'Tip', note: 'Note', warning: 'Warning' };

function ReadmeCallout({ tone, title, children }: { tone: Callout; title: string; children?: ReactNode }) {
  const t = Object.hasOwn(callouts, tone) ? tone : 'note';
  return (
    <aside className={`readme-callout readme-callout-${callouts[t]}`} aria-label={calloutLabel[t]}>
      <p className="readme-callout-title">{title || calloutLabel[t]}</p>
      {children}
    </aside>
  );
}

/** An entity's live value, from the plugin's devices as the page reads them (every few seconds). */
function ReadmeEntity({ ctx, device, entity }: { ctx: SectionContext; device: string; entity: string }) {
  // A plugin of many connections: the devices of the one picked on the page.
  const devices = (ctx.runtime?.devices ?? []).filter((d) => !ctx.instance || !d.instance || d.instance === ctx.instance);
  const found = readmeEntity(devices, device, entity);
  if (!found.found) {
    return (
      <span className="readme-entity muted" title={ctx.runtime ? found.reason : 'The plugin is not running on this hub'}>
        —
      </span>
    );
  }
  const shown = show(found.state);
  return (
    <span className="readme-entity mono" title={`${device ? `${device} · ` : ''}${entity}`}>
      {shown.text}
      {found.unit ? ` ${found.unit}` : ''}
    </span>
  );
}

/**
 * A button that runs a command the manifest declares, through the page's own runner: policy
 * decides at the declared class, a risky or held one asks first, and the hub audits it. Anything
 * else is drawn off, with why.
 */
function ReadmeCommand({ ctx, runner, name, label, device, args }: { ctx: SectionContext; runner: Runner; name: string; label: string; device: string; args: string }) {
  const cmd = readmeCommand(name, args, ctx.view.commands);
  const text = label || name || 'Run';
  if (!cmd.ok) {
    return <Off label={text} reason={cmd.reason} />;
  }
  const action = { command: cmd.spec.name, label: text, args: cmd.args, device: device || undefined };
  const req = actionRequest(action, undefined, undefined);
  const at = commandInstance({
    protocol: ctx.view.protocol,
    instances: ctx.view.instances,
    page: ctx.instance,
    onDevice: req.device !== undefined,
    deviceInstance: req.device ? ctx.runtime?.devices.find((d) => d.id === req.device)?.instance : undefined,
  });
  const decision = decisionOf(ctx, cmd.spec);
  const stopped = ctx.runtime?.state !== 'running';
  const revoked = ctx.view.revoked !== undefined && ctx.view.revoked !== '';
  const reason = revoked
    ? 'Withdrawn by its publisher: its commands are off.'
    : at.blocked
      ? at.blocked
      : decision === 'deny'
        ? `Policy does not allow ${classLabel(cmd.spec.class).toLowerCase()} plugin commands from the web UI.`
        : stopped
          ? `The plugin is ${ctx.runtime?.state ?? 'not running'}.`
          : undefined;
  if (reason) {
    return <Off label={text} reason={reason} cls={cmd.spec.class} />;
  }
  const p: Pending = { action, spec: cmd.spec, req, target: '', instance: at.instance };
  const busy = runner.busy === keyOf(p);
  return (
    <span className="readme-command">
      <Button
        small
        variant={cmd.spec.class === 'dangerous' ? 'danger' : 'secondary'}
        title={`${cmd.spec.description || cmd.spec.name} · ${classLabel(cmd.spec.class)}${decision === 'confirm' ? ' · needs approval' : ''}`}
        disabled={busy}
        onClick={() => {
          runner.run(p);
        }}
      >
        {busy ? `${text}…` : text}
      </Button>
      {/* The command it runs, whatever the README calls the button. */}
      <span className="readme-class muted small">
        <span className="mono">{cmd.spec.name}</span> · {classLabel(cmd.spec.class)}
      </span>
    </span>
  );
}

function Off({ label, reason, cls }: { label: string; reason: string; cls?: 'read' | 'safe' | 'dangerous' }) {
  return (
    <span className="readme-command">
      <Button small variant="secondary" disabled title={reason}>
        {label}
      </Button>
      <span className="readme-class muted small">
        {cls ? `${classLabel(cls)} · ` : ''}
        {reason}
      </span>
    </span>
  );
}

/** A remote image is never fetched: its alt text and where it is, as a link. */
function RemoteImage({ url, alt }: { url: string; alt: string }) {
  const link = linkOf(url);
  return (
    <span className="readme-remote muted small">
      Image not loaded{alt ? `: ${alt}` : ''} ·{' '}
      {link.kind === 'external' ? (
        <a href={link.href} target="_blank" rel="noopener noreferrer">
          {link.host}
        </a>
      ) : null}
    </span>
  );
}

/** A diagram: mermaid, strict, no HTML labels or click handlers, loaded the first time one is drawn. */
function Mermaid({ source }: { source: string }) {
  const theme = useTheme();
  const id = `readme-mermaid-${useId().replace(/[^a-zA-Z0-9]/g, '')}`;
  const [out, setOut] = useState<{ url?: string; width?: number; error?: string }>({});
  useEffect(() => {
    const run = { live: true, url: '' };
    void (async () => {
      try {
        const { default: mermaid } = await import('mermaid');
        // Checked again here: only a body with nothing that could load from the web is drawn.
        const checked = mermaidSource(source);
        if (!checked.ok) {
          throw new Error('the diagram is not one Hearth draws');
        }
        mermaid.initialize(mermaidConfig(theme === 'dark', token('font-sans')));
        const { svg } = await mermaid.render(id, checked.source);
        if (!run.live) {
          return;
        }
        run.url = URL.createObjectURL(new Blob([svg], { type: 'image/svg+xml' }));
        const vb = /viewBox="[\d.-]+ [\d.-]+ ([\d.]+) [\d.]+"/.exec(svg);
        setOut({ url: run.url, width: vb ? Math.ceil(Number(vb[1])) : undefined });
      } catch (err) {
        if (run.live) {
          setOut({ error: err instanceof Error ? err.message : String(err) });
        }
      }
    })();
    return () => {
      run.live = false;
      if (run.url) {
        URL.revokeObjectURL(run.url);
      }
    };
  }, [source, theme, id]);
  if (out.error !== undefined) {
    return (
      <figure className="readme-mermaid">
        <pre>
          <code>{source}</code>
        </pre>
        <figcaption className="muted small">The diagram could not be drawn: {out.error.split('\n')[0]}</figcaption>
      </figure>
    );
  }
  if (out.url === undefined) {
    return <p className="muted small readme-mermaid">Drawing the diagram…</p>;
  }
  // Shown as an image, never put into the page: nothing in it can run or load anything.
  return (
    <figure className="readme-mermaid">
      <img src={out.url} width={out.width} alt={`Diagram: ${source.slice(0, 200)}`} />
    </figure>
  );
}
