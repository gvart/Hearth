// A plugin's README is rendered by the pipeline the page uses (pluginreadme.ts): sanitized, with
// the Hearth blocks, images only from the package and commands only from the manifest.
// Run with `npm test` in web/.

import assert from 'node:assert/strict';
import { existsSync, readdirSync, readFileSync } from 'node:fs';
import { test } from 'node:test';
import { createElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import Markdown from 'react-markdown';
import { linkOf, mermaidConfig, mermaidKind, packagePath, readmeCommand, readmeEntity, readmeOptions, resolveImage } from '../src/pluginreadme.ts';

const ctx = { plugin: 'hello', digest: 'abc123', images: ['docs/arch.png'] };
const render = (md) => renderToStaticMarkup(createElement(Markdown, { ...readmeOptions(ctx), children: md }));

test('a README holds no script, frame, handler or javascript: URL', () => {
  const html = render(
    [
      '# Title',
      '<script>alert(1)</script>',
      '<iframe src="https://evil.example"></iframe>',
      '<img src="x" onerror="alert(1)">',
      '<a href="#" onclick="alert(1)">click</a>',
      '<div style="background:url(javascript:alert(1))">x</div>',
      '[bad](javascript:alert(1)) [data](data:text/html,<script>alert(1)</script>) [vb](vbscript:msgbox)',
      '![pixel](javascript:alert(1))',
      '<form action="/api/v1/session"><input name="password"></form>',
      '- [x] done',
    ].join('\n\n'),
  );
  for (const bad of ['<script', '<iframe', 'onerror', 'onclick', 'javascript:', 'data:text', 'vbscript', '<form', '<input', 'style=']) {
    assert.ok(!html.toLowerCase().includes(bad), `${bad} in ${html}`);
  }
  assert.match(html, /<h1>Title<\/h1>/);
  // A link that is not to the web is its text, not a link.
  assert.match(html, /<span>bad<\/span>/);
});

test('the Hearth blocks become their elements, with only their named attributes', () => {
  const html = render(
    [
      ':::tip[Before you start]\nSet the **URL** first.\n:::',
      ':::warning\nCareful.\n:::',
      'Now: :entity[greeting]{device=hello onclick=x}',
      ':command[Say hello]{name=greet minutes=5 on=true who=you}',
      '```mermaid\ngraph LR; A-->B\n```',
    ].join('\n\n'),
  );
  assert.match(html, /<hearth-callout tone="tip" title="Before you start"><p>Set the <strong>URL<\/strong> first.<\/p><\/hearth-callout>/);
  assert.match(html, /<hearth-callout tone="warning" title="">/);
  assert.match(html, /<hearth-entity entity="greeting" device="hello"><\/hearth-entity>/);
  assert.ok(!html.includes('onclick'), html);
  assert.match(html, /<hearth-command command="greet" label="Say hello" device="" args="\{&quot;minutes&quot;:5,&quot;on&quot;:true,&quot;who&quot;:&quot;you&quot;\}">/);
  assert.match(html, /<hearth-mermaid>graph LR; A--&gt;B\n<\/hearth-mermaid>/);
});

test('only light diagram types are drawn; others show as code with a note', () => {
  assert.equal(mermaidKind('graph LR; A-->B'), 'graph');
  assert.equal(mermaidKind('%% a comment\n%%{init: {}}%%\n\n  sequenceDiagram\n  A->>B: hi'), 'sequenceDiagram');
  assert.equal(mermaidKind('---\nconfig:\n  layout: elk\n---\nflowchart-elk TD\nA-->B'), 'flowchart-elk');
  assert.equal(mermaidKind('---\nnever closed\nflowchart LR'), '');
  for (const kind of ['flowchart TD', 'stateDiagram-v2', 'classDiagram', 'gantt']) {
    assert.match(render('```mermaid\n' + kind + '\n```'), /^<hearth-mermaid>/, kind);
  }
  for (const [src, kind] of [['mindmap\n  root', 'mindmap'], ['pie title x', 'pie'], ['architecture-beta\n  group a', 'architecture-beta'], ['flowchart-elk TD\nA-->B', 'flowchart-elk'], ['', '']]) {
    const html = render('```mermaid\n' + src + '\n```');
    assert.ok(!html.includes('<hearth-mermaid'), html);
    assert.match(html, new RegExp(`^<hearth-diagram-off kind="${kind}" reason="type">`), html);
  }
});

test('a diagram cannot restyle itself, or load anything from the web', () => {
  const css = '* {background-image:url(http://tracker.example/x)}';
  const drawn = (html) => /<hearth-mermaid>([\s\S]*)<\/hearth-mermaid>/.exec(html)?.[1];
  // A directive or front matter is taken out before mermaid sees the diagram: no themeCSS, no htmlLabels.
  for (const src of [
    `%%{init: {"themeCSS": "${css}", "htmlLabels": true, "flowchart": {"htmlLabels": true}}}%%\nflowchart LR\n  A-->B`,
    `%%{\n  init: {"themeCSS": "${css}"}\n}%%\nflowchart LR\n  A-->B`,
    `---\nconfig:\n  themeCSS: "${css}"\n  htmlLabels: true\n---\nflowchart LR\n  A-->B`,
    `\n\n---\ntitle: x\nconfig:\n  themeVariables:\n    fontFamily: "x;background:url(//t/x)"\n---\nflowchart LR\n  A-->B`,
  ]) {
    const body = drawn(render('```mermaid\n' + src + '\n```'));
    assert.ok(body !== undefined, src);
    assert.ok(!/url\(|themeCSS|htmlLabels|themeVariables|%%|---/.test(body), body);
    assert.match(body, /^flowchart LR\n {2}A--&gt;B/);
  }
  // In the diagram itself, a URL, CSS that loads or an image node is not drawn at all.
  for (const src of [
    'flowchart LR\n  A-->B\n  style A background:url(x)',
    'flowchart LR\n  classDef c background-image:image-set("x.png" 1x)\n  A:::c',
    'flowchart LR\n  A["\\75 rl(x)"]',
    'flowchart LR\n  A@{ img: "https://tracker.example/x.png" }',
    'flowchart LR\n  A["see http://tracker.example"]',
    'flowchart LR\n  A["see //tracker.example/x"]',
    'flowchart LR\n  A-->B\n  click A "https://tracker.example"',
  ]) {
    const html = render('```mermaid\n' + src + '\n```');
    assert.equal(drawn(html), undefined, src);
    assert.match(html, /^<hearth-diagram-off kind="flowchart" reason="fetch">/, src);
  }
  // The config mermaid draws with keeps htmlLabels off and locks every key that takes CSS or HTML.
  const cfg = mermaidConfig(true, 'Inter');
  assert.equal(cfg.securityLevel, 'strict');
  assert.equal(cfg.htmlLabels, false);
  assert.equal(cfg.flowchart.htmlLabels, false);
  for (const k of ['themeCSS', 'themeVariables', 'fontFamily', 'altFontFamily', 'flowchart', 'htmlLabels', 'securityLevel', 'secure', 'layout', 'dompurifyConfig']) {
    assert.ok(cfg.secure.includes(k), k);
  }
});

test('an unknown directive, or a colon in prose, stays as written', () => {
  const html = render('Port :8080 and a:b, and :foo[bar]{x=1}.\n\n::video{src=x}\n\n:::danger\nhi\n:::');
  assert.match(html, /Port :8080 and a:b, and :foo\[bar\]\{x=1\}\./);
  assert.match(html, /::video\{src=x\}/);
  assert.match(html, /:::danger/);
  assert.ok(!html.includes('<hearth-'), html);
});

test('images load only from the plugin package; a remote one is never loaded', () => {
  const html = render(
    '![Arch](docs/arch.png) ![Dot](./docs/arch.png) ![Pixel](https://tracker.example/p.gif) ![Up](../secret.png) ![Root](/api/v1/devices) ![Other](docs/other.png) ![Proto](//evil.example/x.png)',
  );
  const srcs = [...html.matchAll(/<img [^>]*src="([^"]*)"/g)].map((m) => m[1]);
  assert.deepEqual(srcs, ['/api/v1/plugins/hello/files/abc123/docs/arch.png', '/api/v1/plugins/hello/files/abc123/docs/arch.png']);
  assert.match(html, /<hearth-remote-image url="https:\/\/tracker.example\/p.gif" alt="Pixel">/);
  assert.ok(!html.includes('src="https://tracker'), html);
  assert.equal((html.match(/<hearth-missing-image/g) ?? []).length, 4);
});

test('image paths never leave the package', () => {
  for (const bad of ['../a.png', 'docs/../../a.png', '/docs/a.png', '//x/a.png', 'docs\\a.png', 'file:///etc/passwd', 'data:image/png;base64,AA', 'docs/a.png?x', 'docs//a.png', 'docs/%2e%2e/a.png']) {
    assert.equal(packagePath(bad), undefined, bad);
  }
  assert.equal(packagePath('./docs/a.png'), 'docs/a.png');
  assert.equal(resolveImage('http://x.example/a.png', ctx).kind, 'remote');
  assert.equal(resolveImage('docs/b.png', ctx).kind, 'none');
});

test('links: the web opens apart with its host shown; nothing else is a link', () => {
  assert.deepEqual(linkOf('https://docs.pi-hole.net/api/'), { kind: 'external', href: 'https://docs.pi-hole.net/api/', host: 'docs.pi-hole.net' });
  assert.deepEqual(linkOf('https://user:pw@evil.example/'), { kind: 'none' });
  assert.equal(linkOf('#setup').kind, 'anchor');
  assert.equal(linkOf('javascript:alert(1)').kind, 'none');
  assert.equal(linkOf('/api/v1/devices').kind, 'none');
});

test('a command button runs only a command the manifest declares', () => {
  const commands = [
    { name: 'greet', class: 'read' },
    { name: 'disable_blocking', class: 'dangerous' },
  ];
  const ok = readmeCommand('disable_blocking', '{"minutes":5}', commands);
  assert.equal(ok.ok, true);
  assert.equal(ok.spec.class, 'dangerous');
  assert.deepEqual(ok.args, { minutes: 5 });
  const undeclared = readmeCommand('reboot', '{}', commands);
  assert.equal(undeclared.ok, false);
  assert.match(undeclared.reason, /declares no command reboot/);
  assert.equal(readmeCommand('', '{}', commands).ok, false);
});

test('an entity shows its state from the plugin devices', () => {
  const devices = [{ id: 'hello', name: 'Hello', entities: [{ id: 'greeting', name: 'Greeting', state: 'Hello, world!' }] }];
  assert.deepEqual(readmeEntity(devices, 'hello', 'greeting'), { found: true, state: 'Hello, world!', unit: undefined });
  assert.equal(readmeEntity(devices, '', 'Greeting').found, true);
  assert.equal(readmeEntity(devices, 'other', 'greeting').found, false);
});

test('the official plugins READMEs render, using only their own commands', () => {
  // Every official plugin ships one.
  const official = readdirSync(new URL('../../plugins/', import.meta.url), { withFileTypes: true })
    .filter((d) => d.isDirectory() && existsSync(new URL(`../../plugins/${d.name}/hearth-plugin.yaml`, import.meta.url)))
    .map((d) => d.name);
  for (const name of ['hello', 'pihole', 'netalertx', 'beszel', 'prometheus', 'openwrt', 'opnsense', 'unifi', 'proxmox', 'esphome', 'talos', 'kubernetes', 'ntfy', 'telegram', 'openai', 'anthropic']) {
    assert.ok(official.includes(name), name);
  }
  for (const name of official) {
    const md = readFileSync(new URL(`../../plugins/${name}/README.md`, import.meta.url), 'utf8');
    const man = readFileSync(new URL(`../../plugins/${name}/hearth-plugin.yaml`, import.meta.url), 'utf8');
    const html = renderToStaticMarkup(createElement(Markdown, { ...readmeOptions({ plugin: name, digest: 'x', images: [] }), children: md }));
    assert.ok(html.includes('<h1>'), name);
    assert.ok(!html.includes('<hearth-diagram-off'), `${name}: a diagram Hearth does not draw`);
    for (const m of html.matchAll(/<hearth-command command="([^"]*)"/g)) {
      // hello shows an undeclared one on purpose: it is the example of a button that is off.
      if (name === 'hello' && m[1] === 'reboot') {
        continue;
      }
      assert.match(man, new RegExp(`- name: ${m[1]}\\n`), `${name}: ${m[1]} is not in its manifest`);
    }
  }
});
