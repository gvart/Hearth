// A hub plugin's README (docs/plugins.md "README"), rendered on its page: GitHub-flavoured
// Markdown, with no HTML and no plugin code, plus Hearth blocks (remark-directive):
//
//   :::tip / :::note / :::warning     a callout
//   :entity[greeting]{device=hello}    an entity's live value, from the plugin's own devices
//   :command[Say hello]{name=greet}    a button that runs a command the manifest declares
//   ```mermaid                          a diagram (mermaid, strict, loaded only when drawn)
//
// The pipeline is here, apart from the components, so the tests run the one the page runs. Every
// block becomes a hearth-* element with named attributes only, then rehype-sanitize runs last:
// anything else a README holds (raw HTML, scripts, event handlers, javascript: URLs) is dropped.
// Images load only from the plugin's own package, by its digest; a remote image is never fetched
// (no tracking pixels): its alt text and URL show as a link instead.

import type { Options } from 'react-markdown';
import remarkDirective from 'remark-directive';
import remarkGfm from 'remark-gfm';
import rehypeSanitize, { defaultSchema } from 'rehype-sanitize';
import type { PluginCommandSpec } from './api/plugins.ts';

/** What a README is rendered for: the plugin, and its package's digest and images. */
export interface ReadmeContext {
  plugin: string;
  digest: string;
  images: string[];
}

/** The longest diagram source drawn; a longer one shows as code. */
export const maxMermaid = 20_000;

/**
 * The diagram types a README may draw: the light ones. The build leaves every other mermaid type
 * out (vite.config.ts), with the large layouts and math (elk, cytoscape, katex) they need, so the
 * binary every agent downloads stays small; a fence of another type shows as code with a note.
 */
export const mermaidKinds = ['flowchart', 'graph', 'sequenceDiagram', 'classDiagram', 'classDiagram-v2', 'stateDiagram', 'stateDiagram-v2', 'gantt'];

/** A diagram's type: the first word after its front matter, directives and comments. */
export function mermaidKind(src: string): string {
  const lines = src.split('\n');
  let i = 0;
  if (lines[0]?.trim() === '---') {
    i = lines.findIndex((l, j) => j > 0 && l.trim() === '---') + 1;
    if (i === 0) {
      return '';
    }
  }
  for (const line of lines.slice(i)) {
    const t = line.trim();
    if (t === '' || t.startsWith('%%')) {
      continue;
    }
    return /^[A-Za-z][\w-]*/.exec(t)?.[0] ?? '';
  }
  return '';
}

/** The tones of a callout, by directive name. */
export const callouts = { tip: 'ok', note: 'neutral', warning: 'warn' } as const;
export type Callout = keyof typeof callouts;

// The trees, as far as this file reads them: mdast and hast nodes are plain objects.
interface Node {
  type: string;
  name?: string;
  tagName?: string;
  value?: string;
  url?: string;
  alt?: string;
  attributes?: Record<string, string | null | undefined>;
  properties?: Record<string, unknown>;
  children?: Node[];
  data?: { hName?: string; hProperties?: Record<string, unknown>; directiveLabel?: boolean };
  position?: { start: { offset?: number }; end: { offset?: number } };
}

const isDirective = (n: Node) => n.type === 'textDirective' || n.type === 'leafDirective' || n.type === 'containerDirective';

function textOf(n: Node): string {
  if (typeof n.value === 'string') {
    return n.value;
  }
  return (n.children ?? []).map(textOf).join('');
}

/** A directive's source, as it was written: an unknown one is shown as text, never dropped. */
function literal(n: Node, source: string): string {
  const a = n.position?.start.offset;
  const b = n.position?.end.offset;
  return a !== undefined && b !== undefined ? source.slice(a, b) : `:${n.name ?? ''}`;
}

/** A command's args: every attribute but name and device, numbers and true/false typed. */
export function commandArgs(attrs: Record<string, string | null | undefined>): Record<string, unknown> {
  const out: Record<string, unknown> = {};
  for (const [k, raw] of Object.entries(attrs)) {
    if (k === 'name' || k === 'device' || k === 'id' || k === 'class' || raw === null || raw === undefined) {
      continue;
    }
    out[k] = /^-?\d+(\.\d+)?$/.test(raw) ? Number(raw) : raw === 'true' ? true : raw === 'false' ? false : raw;
  }
  return out;
}

/** Turns the Hearth directives into hearth-* elements, and any other directive back into its text. */
function remarkHearth() {
  return (tree: Node, file: { value?: unknown }) => {
    const source = typeof file.value === 'string' ? file.value : '';
    const walk = (parent: Node) => {
      const kids = parent.children;
      if (!kids) {
        return;
      }
      for (const [i, n] of kids.entries()) {
        if (!isDirective(n)) {
          walk(n);
          continue;
        }
        const attrs = n.attributes ?? {};
        const name = n.name ?? '';
        if (n.type === 'containerDirective' && Object.hasOwn(callouts, name)) {
          const first = n.children?.[0];
          let title = '';
          if (first?.type === 'paragraph' && first.data?.directiveLabel) {
            title = textOf(first);
            n.children = n.children?.slice(1);
          }
          n.data = { hName: 'hearth-callout', hProperties: { tone: name, title } };
          walk(n);
          continue;
        }
        if (n.type !== 'containerDirective' && name === 'entity') {
          n.data = { hName: 'hearth-entity', hProperties: { entity: textOf(n).trim(), device: attrs.device ?? '' } };
          n.children = [];
          continue;
        }
        if (n.type !== 'containerDirective' && name === 'command') {
          n.data = {
            hName: 'hearth-command',
            hProperties: {
              command: attrs.name ?? '',
              label: textOf(n).trim(),
              device: attrs.device ?? '',
              args: JSON.stringify(commandArgs(attrs)),
            },
          };
          n.children = [];
          continue;
        }
        // Not a Hearth block: "Port :8080" or "a:b" stays as written.
        const text: Node = { type: 'text', value: literal(n, source) };
        kids[i] = n.type === 'textDirective' ? text : { type: 'paragraph', children: [text] };
      }
    };
    walk(tree);
  };
}

/** Where an image of a README comes from: the plugin's package, the web (never loaded), or nowhere. */
export type ImageSource = { kind: 'package'; path: string; url: string } | { kind: 'remote'; url: string } | { kind: 'none'; reason: string };

/** A path of the package as a README names it (docs/a.png, ./docs/a.png): never out of it. */
export function packagePath(src: string): string | undefined {
  if (src === '' || /^[a-z][a-z0-9+.-]*:/i.test(src) || src.startsWith('/') || src.includes('\\') || /[?#%]/.test(src)) {
    return undefined;
  }
  const parts = src.split('/').filter((p) => p !== '.');
  if (parts.some((p) => p === '' || p === '..')) {
    return undefined;
  }
  return parts.join('/');
}

export function resolveImage(src: string, ctx: ReadmeContext): ImageSource {
  if (/^https?:\/\//i.test(src)) {
    return { kind: 'remote', url: src };
  }
  const path = packagePath(src);
  if (path === undefined) {
    return { kind: 'none', reason: 'not an image of the plugin' };
  }
  if (!ctx.images.includes(path)) {
    return { kind: 'none', reason: `${path} is not in the plugin's package` };
  }
  const enc = encodeURIComponent;
  return { kind: 'package', path, url: `/api/v1/plugins/${enc(ctx.plugin)}/files/${enc(ctx.digest)}/${path.split('/').map(enc).join('/')}` };
}

/** A link a README may hold: to the web (opened apart), to a heading of the page, or a mail. */
export type Link = { kind: 'external'; href: string; host: string } | { kind: 'anchor'; href: string } | { kind: 'mail'; href: string } | { kind: 'none' };

export function linkOf(href: string): Link {
  if (href.startsWith('#')) {
    return { kind: 'anchor', href };
  }
  if (/^mailto:/i.test(href)) {
    return { kind: 'mail', href };
  }
  if (/^https?:\/\//i.test(href)) {
    try {
      const u = new URL(href);
      if (u.username || u.password) {
        return { kind: 'none' };
      }
      return { kind: 'external', href: u.href, host: u.host };
    } catch {
      return { kind: 'none' };
    }
  }
  return { kind: 'none' };
}

function el(tagName: string, properties: Record<string, unknown>, children: Node[]): Node {
  return { type: 'element', tagName, properties, children };
}

/** Images from the package only, links checked, mermaid fences as diagrams: before sanitize runs. */
function rehypeHearth(ctx: ReadmeContext) {
  return () => (tree: Node) => {
    const walk = (parent: Node) => {
      const kids = parent.children;
      if (!kids) {
        return;
      }
      for (const [i, n] of kids.entries()) {
        if (n.type !== 'element') {
          continue;
        }
        const p = n.properties ?? {};
        if (n.tagName === 'img') {
          const src = typeof p.src === 'string' ? p.src : '';
          const alt = typeof p.alt === 'string' ? p.alt : '';
          const img = resolveImage(src, ctx);
          kids[i] =
            img.kind === 'package'
              ? el('img', { src: img.url, alt, loading: 'lazy' }, [])
              : img.kind === 'remote'
                ? el('hearth-remote-image', { url: img.url, alt }, [])
                : el('hearth-missing-image', { alt, reason: img.reason }, []);
          continue;
        }
        if (n.tagName === 'a') {
          const link = linkOf(typeof p.href === 'string' ? p.href : '');
          if (link.kind === 'none') {
            kids[i] = el('span', {}, n.children ?? []);
          } else {
            n.properties = { ...p, href: link.href };
          }
        }
        if (n.tagName === 'pre') {
          const code = n.children?.[0];
          const cls = code?.properties?.className;
          const lang = Array.isArray(cls) ? cls : [];
          if (code?.tagName === 'code' && lang.includes('language-mermaid')) {
            const src = textOf(code);
            const kind = mermaidKind(src);
            if (!mermaidKinds.includes(kind)) {
              kids[i] = el('hearth-diagram-off', { kind }, [{ type: 'text', value: src }]);
              continue;
            }
            if (src.length <= maxMermaid) {
              kids[i] = el('hearth-mermaid', {}, [{ type: 'text', value: src }]);
              continue;
            }
          }
        }
        const cur = kids[i];
        if (cur) {
          walk(cur);
        }
      }
    };
    walk(tree);
  };
}

/** What sanitize keeps: GitHub's schema, without its inputs, plus the Hearth blocks and their named attributes. */
export const readmeSchema = {
  ...defaultSchema,
  tagNames: [
    ...(defaultSchema.tagNames ?? []).filter((t) => t !== 'input'),
    'hearth-callout',
    'hearth-entity',
    'hearth-command',
    'hearth-mermaid',
    'hearth-diagram-off',
    'hearth-remote-image',
    'hearth-missing-image',
  ],
  attributes: {
    ...defaultSchema.attributes,
    img: ['src', 'alt', 'loading'],
    'hearth-callout': ['tone', 'title'],
    'hearth-entity': ['entity', 'device'],
    'hearth-command': ['command', 'label', 'device', 'args'],
    'hearth-diagram-off': ['kind'],
    'hearth-remote-image': ['url', 'alt'],
    'hearth-missing-image': ['alt', 'reason'],
  },
  protocols: { href: ['http', 'https', 'mailto'], src: [] as string[] },
};

/** The options react-markdown renders a README with: the same here, in the page and in the tests. */
export function readmeOptions(ctx: ReadmeContext): Pick<Options, 'remarkPlugins' | 'rehypePlugins' | 'skipHtml'> {
  return {
    remarkPlugins: [remarkGfm, remarkDirective, remarkHearth],
    rehypePlugins: [rehypeHearth(ctx), [rehypeSanitize, readmeSchema]],
    skipHtml: true,
  };
}

/** A :command button: the command the manifest declares, or why it is off. */
export type ReadmeCommand = { ok: true; spec: PluginCommandSpec; args: Record<string, unknown> } | { ok: false; reason: string };

export function readmeCommand(name: string, argsJSON: string, commands: PluginCommandSpec[]): ReadmeCommand {
  if (name === '') {
    return { ok: false, reason: 'This button names no command.' };
  }
  const spec = commands.find((c) => c.name === name);
  if (!spec) {
    return { ok: false, reason: `The plugin declares no command ${name}: nothing to run.` };
  }
  let args: Record<string, unknown> = {};
  try {
    const v: unknown = JSON.parse(argsJSON || '{}');
    if (v && typeof v === 'object' && !Array.isArray(v)) {
      args = v as Record<string, unknown>;
    }
  } catch {
    // none
  }
  return { ok: true, spec, args };
}

/** An entity's state, as an :entity shows it, from the plugin's own devices. */
export function readmeEntity(
  devices: { id: string; name: string; entities: { id: string; name: string; unit?: string; state: unknown }[] }[],
  device: string,
  entity: string,
): { found: true; state: unknown; unit?: string } | { found: false; reason: string } {
  const pick = device === '' ? devices : devices.filter((d) => d.id === device || d.name === device);
  for (const d of pick) {
    const e = d.entities.find((x) => x.id === entity || x.name === entity);
    if (e) {
      return { found: true, state: e.state, unit: e.unit };
    }
  }
  return { found: false, reason: device ? `No entity ${entity} on ${device} now.` : `No entity ${entity} now.` };
}
