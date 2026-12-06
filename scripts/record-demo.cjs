// SPDX-License-Identifier: AGPL-3.0-only
//
// Records the "any device in 10 s" demo: drives a running hub's web UI with
// Playwright (Add device, create the install command), runs that command for
// real on a fresh device, and records the UI and the device's terminal side by
// side as two videos with the same clock. scripts/record-demo.sh starts the hub
// and the device and turns the videos into the GIF/MP4/WebM; run that.
//
// Env: HUB_URL (web UI), ADMIN_PASSWORD, OUT (directory for the videos),
// DEVICE_NAME, DEMO_MODE (docker: run the "Install and join" command in the
// container DEMO_CONTAINER; local: run the "Join only" command with HEARTH_BIN
// and a fresh --data-dir AGENT_DIR on this machine), CHROMIUM (optional browser).

const { chromium } = require('playwright');
const { spawn, spawnSync } = require('node:child_process');
const fs = require('node:fs');
const path = require('node:path');

const env = (k, d) => process.env[k] ?? d;
const HUB_URL = env('HUB_URL', 'http://hub.localhost:17080');
const OUT = env('OUT', '.');
const MODE = env('DEMO_MODE', 'docker');
const DEVICE = env('DEVICE_NAME', 'fresh-device');
const UI = { width: 600, height: 660 };
const TERM = { width: 600, height: 280 };

const termHTML = `<!doctype html><meta charset=utf-8><style>
html,body{margin:0;height:100%;background:#16161a;color:#e6e6e6;font:15px/1.45 ui-monospace,SFMono-Regular,Menlo,monospace}
header{display:flex;justify-content:space-between;padding:8px 16px;background:#222227;color:#a0a0a8;font:600 15px system-ui,sans-serif}
#t{color:#f76707;font-variant-numeric:tabular-nums}
#o{padding:10px 16px;white-space:pre-wrap;overflow-wrap:anywhere;overflow:hidden;height:calc(100% - 56px);display:flex;flex-direction:column;justify-content:flex-end}
.c{color:#fff}.c::before{content:"$ ";color:#7ee787}.d{color:#9a9aa2}.ok{color:#7ee787}
</style><header><span>${MODE === 'docker' ? 'fresh debian:12 container' : 'fresh agent, this machine (Join only)'} · terminal</span><span id=t></span></header><div id=o></div>`;

async function main() {
	const browser = await chromium.launch(process.env.CHROMIUM ? { executablePath: process.env.CHROMIUM } : {});
	const uiCtx = await browser.newContext({ viewport: UI, recordVideo: { dir: path.join(OUT, 'ui'), size: UI } });
	const termCtx = await browser.newContext({ viewport: TERM, recordVideo: { dir: path.join(OUT, 'term'), size: TERM } });
	const t0 = Date.now();
	const ui = await uiCtx.newPage();
	const term = await termCtx.newPage();
	await term.setContent(termHTML);
	const marks = {};
	const mark = (k) => (marks[k] = (Date.now() - t0) / 1000);

	const print = (text, cls = '') =>
		term.evaluate(([text, cls]) => {
			const d = document.createElement('div');
			d.className = cls;
			d.textContent = text;
			document.getElementById('o').append(d);
		}, [text, cls]).catch(() => {});
	const type = async (cmd) => {
		const d = await term.evaluateHandle(() => {
			const d = document.createElement('div');
			d.className = 'c';
			document.getElementById('o').append(d);
			return d;
		});
		for (let i = 0; i < cmd.length; i += 4) {
			await d.evaluate((d, s) => (d.textContent = s), cmd.slice(0, i + 4));
			await term.waitForTimeout(12);
		}
	};
	await ui.goto(HUB_URL);
	// The hub's loopback-only notice ("This command works on this computer only")
	// names this machine's LAN address; a hub on a LAN does not show it.
	if (MODE === 'local') await ui.addStyleTag({ content: '.add-reach{display:none!important}' });
	await ui.getByLabel('Admin password').fill(env('ADMIN_PASSWORD', ''));
	await ui.getByLabel('Admin password').press('Enter');
	await ui.getByRole('button', { name: /Add device/ }).first().waitFor();
	// Before the clip starts: show, for real, that the device is fresh, so the
	// terminal is not an empty pane in the first frame.
	const fresh =
		MODE === 'docker'
			? [['. /etc/os-release; echo "$PRETTY_NAME"'], ['command -v hearth || echo "hearth: not installed"']]
			: [[`ls ${env('AGENT_DIR', 'agent')} 2>&1 || true`]];
	for (const [cmd] of fresh) {
		const argv = MODE === 'docker' ? ['docker', 'exec', env('DEMO_CONTAINER', 'hearth-demo-device'), 'sh', '-c', cmd] : ['sh', '-c', cmd];
		await type(cmd);
		const r = spawnSync(argv[0], argv.slice(1), { encoding: 'utf8' });
		for (const line of (r.stdout + r.stderr).split('\n').filter(Boolean)) await print(line, 'd');
	}
	await ui.waitForTimeout(800);
	mark('start');

	await ui.getByRole('button', { name: /Add device/ }).first().click();
	await ui.getByText('Name, expiry and labels').click();
	await ui.getByLabel('Device name').pressSequentially(DEVICE, { delay: 40 });
	await ui.waitForTimeout(300);
	await ui.getByRole('button', { name: 'Create install command' }).click();
	const install = ui.getByText(/install\.sh \| HEARTH_TOKEN=/).first();
	await install.waitFor();
	const installCmd = (await install.innerText()).trim();
	const token = installCmd.match(/HEARTH_TOKEN=(hearth2\.[\w.-]+)/)[1];
	const short = (s) => s.replace(token, 'hearth2.…');
	await ui.waitForTimeout(1500);

	// The device side: the dialog's own command, run for real.
	let steps;
	if (MODE === 'docker') {
		const c = env('DEMO_CONTAINER', 'hearth-demo-device');
		steps = [
			{ show: short(installCmd), argv: ['docker', 'exec', c, 'sh', '-c', installCmd] },
			{ show: 'hearth agent run --data-dir /var/lib/hearth/agent', argv: ['docker', 'exec', c, 'hearth', 'agent', 'run', '--data-dir', '/var/lib/hearth/agent'], keep: true },
		];
	} else {
		await ui.getByText('Hearth already installed, or no root?').click();
		await ui.waitForTimeout(900);
		const bin = env('HEARTH_BIN', 'hearth');
		const dir = env('AGENT_DIR', 'agent');
		steps = [
			{ show: `HEARTH_TOKEN=hearth2.… hearth agent join --data-dir ${dir}`, argv: [bin, 'agent', 'join', '--data-dir', dir], env: { HEARTH_TOKEN: token } },
			{ show: `hearth agent run --data-dir ${dir}`, argv: [bin, 'agent', 'run', '--data-dir', dir], keep: true },
		];
	}

	let timer;
	const children = [];
	const run = (s) =>
		new Promise((resolve, reject) => {
			const p = spawn(s.argv[0], s.argv.slice(1), { env: { ...process.env, ...s.env } });
			children.push(p);
			const onData = (b) => {
				for (const line of b.toString().split('\n').filter(Boolean)) {
					// slog lines: show the message and its key fields, not the timestamp.
					const msg = line.replace(/^time=\S+ /, '').replace(/ device_id=\S+/, '');
					print(short(msg).replace(process.cwd() + '/', ''), /done|connected|Enrolled/.test(msg) ? 'ok' : 'd');
				}
			};
			p.stdout.on('data', onData);
			p.stderr.on('data', onData);
			if (s.keep) return resolve(p);
			p.on('exit', (code) => (code === 0 ? resolve(p) : reject(new Error(`${s.argv.join(' ')}: exit ${code}`))));
		});

	const started = Date.now();
	mark('device');
	timer = setInterval(() => term.evaluate((s) => (document.getElementById('t').textContent = s), `${((Date.now() - started) / 1000).toFixed(1)} s`).catch(() => {}), 100);
	// Online in the hub, as the UI's own API reports it (the dialog says
	// "joined" as soon as the device enrolled, before its agent connects).
	const online = (async () => {
		for (;;) {
			const r = await ui.request.get(new URL('/api/v1/devices', HUB_URL).href);
			if (r.ok() && (await r.json()).devices.some((d) => d.name === DEVICE && d.status === 'online')) return Date.now();
			if (Date.now() - started > 60000) throw new Error('device not online within 60 s');
			await new Promise((r) => setTimeout(r, 100));
		}
	})();
	for (const s of steps) {
		await type(s.show);
		await run(s);
	}
	const visible = ((await online) - started) / 1000;
	clearInterval(timer);
	mark('visible');
	await term.evaluate((s) => {
		const t = document.getElementById('t');
		t.textContent = s;
		t.style.color = '#7ee787';
	}, `online after ${visible.toFixed(1)} s`);
	await ui.waitForTimeout(2200);
	await ui.getByRole('button', { name: 'Done' }).click();
	await ui.getByRole('link', { name: 'Devices' }).first().click();
	await ui.getByText(DEVICE).first().waitFor();
	await ui.waitForTimeout(2500);
	mark('end');

	await uiCtx.close();
	await termCtx.close();
	await browser.close();
	for (const p of children) p.kill();
	const vid = (d) => path.join(OUT, d, fs.readdirSync(path.join(OUT, d)).find((f) => f.endsWith('.webm')));
	fs.writeFileSync(path.join(OUT, 'marks.json'), JSON.stringify({ ...marks, visible, ui: vid('ui'), term: vid('term') }, null, 2));
	console.log(`device visible in the UI ${visible.toFixed(1)} s after its command started`);
}

main().catch((e) => {
	console.error(e);
	process.exit(1);
});
