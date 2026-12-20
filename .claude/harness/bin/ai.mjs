#!/usr/bin/env node
// @ts-check
// NORDbrise AI Control Center. Run from the project root:
//
//   node .claude/harness/bin/ai.mjs status | providers | agents | assignments | runs [--since <date>]
//   node .claude/harness/bin/ai.mjs route --agent <a> [--title <t>] [--label <l>]… [--file <f>]… [--category <c>]
//                                         [--runtime <r>] [--provider <p>] [--model <m>]
//   node .claude/harness/bin/ai.mjs recommend
//   Founder only (refused when HARNESS_AUTONOMOUS=1):
//   node .claude/harness/bin/ai.mjs providers check|test <name> [--model <m>]
//   node .claude/harness/bin/ai.mjs enable|disable <provider>
//   node .claude/harness/bin/ai.mjs set <config.path> <json value>
//   node .claude/harness/bin/ai.mjs credentials set <provider>   (key from stdin, stored 0600 outside the repo)
//   node .claude/harness/bin/ai.mjs credentials delete <provider>
//   node .claude/harness/bin/ai.mjs bench [--target <provider>/<model>]… [--task <t>]… [--repeat <n>]
//   node .claude/harness/bin/ai.mjs serve [--port <n>]   (local web UI on 127.0.0.1 with a one-time token)
//
// Output is JSON except for status. Never prints a credential.
import { randomBytes, timingSafeEqual } from 'node:crypto';
import { createServer } from 'node:http';
import { readFileSync, realpathSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { storeCredential } from '../lib/config.mjs';
import { applyChanges, assignments, agents, checkProvider, explainRoute, monitor, openContext, provider, snapshot, stats, testProvider } from '../lib/control.mjs';
import { runBenchmark, TASKS } from '../lib/bench.mjs';
import { recommend } from '../lib/optimize.mjs';
import { providerStates } from '../lib/providers/index.mjs';
import { APP_CSS, APP_JS, INDEX_HTML } from '../lib/ui.mjs';
import { parseSince } from './metrics.mjs';

const READ_ONLY = new Set(['status', 'providers', 'agents', 'assignments', 'runs', 'route', 'recommend', 'help']);
const USAGE = 'usage: ai.mjs status|providers|agents|assignments|runs|route|recommend|enable|disable|set|credentials|bench|serve (see the header of bin/ai.mjs)';

/** @param {string[]} rest @param {string[]} multi */
function flags(rest, multi = []) {
  /** @type {Record<string, any>} */
  const f = {};
  /** @type {string[]} */
  const pos = [];
  for (let i = 0; i < rest.length; i += 1) {
    const k = rest[i];
    if (!k.startsWith('--')) { pos.push(k); continue; }
    const name = k.slice(2);
    const v = rest[i + 1];
    if (name === 'json' && (v === undefined || v.startsWith('--'))) { f.json = 'true'; continue; }
    if (v === undefined || v.startsWith('--')) throw new Error(`${k} needs a value`);
    i += 1;
    if (multi.includes(name)) (f[name] ??= []).push(v); else f[name] = v;
  }
  return { f, pos };
}

const json = (/** @type {unknown} */ v) => `${JSON.stringify(v, null, 2)}\n`;

/** Short human status. @param {any} s */
function statusText(s) {
  const lines = [`NORDbrise AI Control Center: ${s.project}${s.harnessVersion ? ` (harness ${s.harnessVersion.slice(0, 7)})` : ''}`,
    `config: ${s.configFile}${s.configSource === 'origin/main' ? ' as merged on origin/main (autonomous run)' : ''}${s.configExists ? '' : ' (not present: defaults)'}${s.configWorkingCopyDiffers ? '; WARNING: the working copy differs and is ignored' : ''}; billed APIs ${s.policy.allowBilledApi ? 'ALLOWED' : 'off (hard limit: cost is always zero)'}`, '', 'Providers:'];
  for (const p of s.providers) {
    lines.push(`  ${p.usable ? '●' : '○'} ${p.name.padEnd(10)} ${p.type.padEnd(18)} ${p.billing.padEnd(12)} ${p.data.padEnd(8)} key:${p.credential.padEnd(10)} ${p.usable ? 'usable' : p.reasons.join('; ') || 'no credential'}`);
  }
  lines.push('', 'Agents (standard / fast lane):');
  for (const [a, v] of Object.entries(s.assignments)) {
    const fmt = (/** @type {any} */ x) => (x.error ? `ERROR ${x.error}` : `${x.runtime}:${x.provider}/${x.model}`);
    lines.push(`  ${a.padEnd(18)} ${v.enabled ? `${fmt(v.standard)}  /  ${fmt(v.fastLane)}` : 'disabled'}`);
  }
  lines.push('', `Running: ${s.monitor.running.length}, completed: ${s.monitor.completed.length}, failed: ${s.monitor.failed.length} (local records in ${s.stateDir})`);
  if (s.recommendations.length) lines.push(`Recommendations: ${s.recommendations.length} (ai.mjs recommend)`);
  return `${lines.join('\n')}\n`;
}

/**
 * @param {string[]} argv
 * @param {{ projectDir?: string, env?: Record<string, string | undefined>, contextDeps?: any, stdin?: () => string, listen?: (srv: any) => void }} [deps]
 */
export async function main(argv, deps = {}) {
  const [cmd = 'help', ...rest] = argv;
  const env = deps.env ?? process.env;
  const projectDir = deps.projectDir ?? process.cwd();
  if (env.HARNESS_AUTONOMOUS === '1' && !(READ_ONLY.has(cmd) && !(cmd === 'providers' && rest.length))) {
    return { code: 1, stdout: '', stderr: `ai.mjs ${cmd}${rest[0] && cmd === 'providers' ? ` ${rest[0]}` : ''}: only the founder runs this, never an autonomous run\n` };
  }
  try {
    if (cmd === 'help') return { code: 0, stdout: `${USAGE}\n`, stderr: '' };
    const ctx = openContext(projectDir, { ...deps.contextDeps, env });
    switch (cmd) {
      case 'status': {
        const { f } = flags(rest);
        const s = snapshot(ctx);
        return { code: 0, stdout: f.json === 'true' ? json(s) : statusText(s), stderr: '' };
      }
      case 'providers': {
        const [sub, name] = rest;
        if (!sub) return { code: 0, stdout: json(providerStates(ctx.config, { env: ctx.env })), stderr: '' };
        if (!name) throw new Error('name a provider');
        if (sub === 'check' || sub === 'models') { const r = await checkProvider(ctx, name); return { code: r.ok ? 0 : 1, stdout: json(r), stderr: '' }; }
        if (sub === 'test') { const { f } = flags(rest.slice(2)); const r = await testProvider(ctx, name, f.model); return { code: r.ok ? 0 : 1, stdout: json(r), stderr: '' }; }
        throw new Error(`unknown providers subcommand ${sub}`);
      }
      case 'agents': return { code: 0, stdout: json(agents(ctx)), stderr: '' };
      case 'assignments': {
        // Exit 1 when an agent has no valid assignment, so the orchestrator falls back to its rule.
        const a = assignments(ctx);
        const broken = Object.entries(a).filter(([, v]) => v.standard?.error || v.fastLane?.error).map(([k]) => k);
        return { code: broken.length ? 1 : 0, stdout: json(a), stderr: broken.length ? `no valid assignment for ${broken.join(', ')}\n` : '' };
      }
      case 'runs': {
        const { f } = flags(rest);
        const since = f.since ? parseSince(f.since) : undefined;
        if (f.since && since === null) throw new Error('--since takes YYYY-MM-DD or an ISO time');
        return { code: 0, stdout: json(monitor(ctx, { since: since ?? undefined })), stderr: '' };
      }
      case 'route': {
        const { f } = flags(rest, ['label', 'file']);
        if (!f.agent) throw new Error('--agent is required');
        const r = explainRoute(ctx, { agent: f.agent, title: f.title, labels: f.label, files: f.file, category: f.category, author: f.author,
          override: { runtime: f.runtime, provider: f.provider, model: f.model } });
        return { code: 0, stdout: json(r), stderr: '' };
      }
      case 'recommend': {
        const recs = recommend(ctx.config, stats(ctx), { routeFor: (agent, category) => { try { const r = explainRoute(ctx, { agent, category }); return { provider: r.provider, model: r.model }; } catch { return null; } } });
        return { code: 0, stdout: json(recs), stderr: '' };
      }
      case 'enable': case 'disable': {
        const [name] = rest;
        if (!name || !ctx.config.providers[name]) throw new Error('name a configured provider');
        applyChanges(ctx, { [`providers.${name}.enabled`]: cmd === 'enable' });
        const st = providerStates(ctx.config, { env: ctx.env }).find((p) => p.name === name);
        return { code: 0, stdout: json(st), stderr: st?.usable || cmd === 'disable' ? '' : `note: ${name} is enabled but not usable: ${st?.reasons.join('; ') || 'no credential'}\n` };
      }
      case 'set': {
        const [p, raw] = rest;
        if (!p || raw === undefined) throw new Error('usage: set <config.path> <json value>');
        let value;
        try { value = JSON.parse(raw); } catch { throw new Error('the value must be JSON (strings in quotes)'); }
        applyChanges(ctx, { [p]: value });
        return { code: 0, stdout: `saved ${ctx.configFile}\n`, stderr: '' };
      }
      case 'credentials': {
        const [sub, name] = rest;
        if (!name || !ctx.config.providers[name]?.apiKeyEnv) throw new Error('name a provider that uses an API key');
        if (sub === 'set') { storeCredential(name, (deps.stdin ?? (() => readFileSync(0, 'utf8')))().trim(), env); return { code: 0, stdout: `stored the key for ${name} (0600, outside the repository; ${ctx.config.providers[name].apiKeyEnv} in the environment wins)\n`, stderr: '' }; }
        if (sub === 'delete') { storeCredential(name, null, env); return { code: 0, stdout: `deleted the stored key for ${name}\n`, stderr: '' }; }
        throw new Error('credentials set|delete <provider>');
      }
      case 'bench': {
        const { f } = flags(rest, ['target', 'task']);
        const tasks = f.task ?? TASKS;
        if (tasks.some((/** @type {string} */ t) => !TASKS.includes(t))) throw new Error(`tasks: ${TASKS.join(', ')}`);
        const repeat = f.repeat ? Number(f.repeat) : 1;
        if (!Number.isInteger(repeat) || repeat < 1 || repeat > 10) throw new Error('--repeat must be 1..10');
        const targets = (f.target ?? defaultTargets(ctx)).map((/** @type {string} */ t) => {
          const [p, ...m] = t.split('/');
          return { provider: provider(ctx, p), model: m.join('/') };
        });
        if (!targets.length) throw new Error('no usable provider/model to benchmark');
        const r = await runBenchmark(targets, { tasks, repeat, record: (x) => ctx.store.append('bench', x), onProgress: (/** @type {any} */ x) => process.stderr.write(`${x.provider}/${x.model} ${x.task}: ${x.ok ? 'ok' : 'FAIL'} ${Math.round(x.durationMs / 100) / 10}s\n`) });
        return { code: 0, stdout: json({ note: 'All figures measured in this run; costs carry their basis or are null.', summary: r.summary }), stderr: '' };
      }
      case 'serve': {
        const { f } = flags(rest);
        const port = f.port === undefined ? 4777 : Number(f.port);
        if (!Number.isInteger(port) || port < 0 || port > 65535) throw new Error('--port must be 0..65535');
        const srv = createControlServer(projectDir, { env, contextDeps: deps.contextDeps });
        await new Promise((r) => srv.server.listen(port, '127.0.0.1', () => r(undefined)));
        const addr = /** @type {any} */ (srv.server.address());
        deps.listen?.(srv);
        process.stderr.write(`Control Center: http://127.0.0.1:${addr.port}/#token=${srv.token}\n(only on this machine; the token is valid until you stop the server with Ctrl+C)\n`);
        return await new Promise((r) => srv.server.on('close', () => r({ code: 0, stdout: '', stderr: '' })));
      }
      default: return { code: 2, stdout: '', stderr: `${USAGE}\n` };
    }
  } catch (err) {
    return { code: 1, stdout: '', stderr: `ai.mjs: ${err instanceof Error ? err.message : String(err)}\n` };
  }
}

/** Every usable provider's models, for a benchmark without explicit targets. @param {any} ctx */
function defaultTargets(ctx) {
  return providerStates(ctx.config, { env: ctx.env }).filter((p) => p.usable).flatMap((p) => p.models.map((/** @type {any} */ m) => `${p.name}/${m.id}`));
}

/**
 * The local web UI and its JSON API. Loopback only, a random token per start (sent as a Bearer
 * header, never in a cookie, so no CSRF), Host and Origin checked (no DNS rebinding), strict CSP,
 * no credential ever in a response. Refused in autonomous runs.
 * @param {string} projectDir @param {{ env?: Record<string, string | undefined>, contextDeps?: any, token?: string }} [opts]
 */
export function createControlServer(projectDir, opts = {}) {
  const env = opts.env ?? process.env;
  if (env.HARNESS_AUTONOMOUS === '1') throw new Error('the Control Center UI never runs in autonomous runs');
  const token = opts.token ?? randomBytes(24).toString('base64url');
  const tokenBuf = Buffer.from(`Bearer ${token}`);
  /** @type {Map<string, any>} */
  const jobs = new Map();
  const ctxOf = () => openContext(projectDir, { ...opts.contextDeps, env });
  const headers = {
    'content-security-policy': "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self' data:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'",
    'x-content-type-options': 'nosniff', 'referrer-policy': 'no-referrer', 'x-frame-options': 'DENY', 'cache-control': 'no-store',
  };
  const server = createServer(async (req, res) => {
    /** @param {number} code @param {string} type @param {string} body */
    const send = (code, type, body) => { res.writeHead(code, { ...headers, 'content-type': type }); res.end(body); };
    const sendJson = (/** @type {number} */ code, /** @type {unknown} */ v) => send(code, 'application/json; charset=utf-8', JSON.stringify(v));
    try {
      const addr = /** @type {any} */ (server.address());
      const hosts = [`127.0.0.1:${addr.port}`, `localhost:${addr.port}`];
      if (!hosts.includes(String(req.headers.host))) return sendJson(421, { error: 'wrong host' });
      const url = new URL(req.url ?? '/', `http://${req.headers.host}`);
      if (req.method === 'GET' && url.pathname === '/') return send(200, 'text/html; charset=utf-8', INDEX_HTML);
      if (req.method === 'GET' && url.pathname === '/app.js') return send(200, 'text/javascript; charset=utf-8', APP_JS);
      if (req.method === 'GET' && url.pathname === '/app.css') return send(200, 'text/css; charset=utf-8', APP_CSS);
      if (!url.pathname.startsWith('/api/')) return sendJson(404, { error: 'not found' });
      const auth = Buffer.from(String(req.headers.authorization ?? ''));
      if (auth.length !== tokenBuf.length || !timingSafeEqual(auth, tokenBuf)) return sendJson(401, { error: 'token missing or wrong' });
      const origin = req.headers.origin;
      if (origin !== undefined && !hosts.map((h) => `http://${h}`).includes(origin)) return sendJson(403, { error: 'wrong origin' });
      /** @type {any} */
      let body = {};
      if (req.method === 'POST' || req.method === 'DELETE') {
        if (req.method === 'POST' && !String(req.headers['content-type'] ?? '').startsWith('application/json')) return sendJson(415, { error: 'JSON only' });
        let raw = '';
        for await (const chunk of req) { raw += chunk; if (raw.length > 65_536) return sendJson(413, { error: 'too large' }); }
        if (raw) { try { body = JSON.parse(raw); } catch { return sendJson(400, { error: 'invalid JSON' }); } }
      }
      const ctx = ctxOf();
      const parts = url.pathname.split('/').filter(Boolean); // api, ...
      if (req.method === 'GET' && url.pathname === '/api/state') return sendJson(200, snapshot(ctx));
      if (req.method === 'POST' && parts[1] === 'providers' && parts[3] === 'check') return sendJson(200, await checkProvider(ctx, parts[2]));
      if (req.method === 'POST' && parts[1] === 'providers' && parts[3] === 'test') return sendJson(200, await testProvider(ctx, parts[2], body.model));
      if (req.method === 'POST' && url.pathname === '/api/route') return sendJson(200, explainRoute(ctx, { ...body, agent: String(body.agent ?? '') }));
      if (req.method === 'POST' && url.pathname === '/api/config') { applyChanges(ctx, body.changes); return sendJson(200, snapshot(ctx)); }
      if (parts[1] === 'credentials' && parts[2] && ctx.config.providers[parts[2]]?.apiKeyEnv) {
        if (req.method === 'POST') { storeCredential(parts[2], String(body.value ?? ''), env); return sendJson(200, { stored: true }); }
        if (req.method === 'DELETE') { storeCredential(parts[2], null, env); return sendJson(200, { deleted: true }); }
      }
      if (req.method === 'POST' && url.pathname === '/api/bench') {
        const targets = (Array.isArray(body.targets) && body.targets.length ? body.targets : defaultTargets(ctx)).map((/** @type {string} */ t) => {
          const [p, ...m] = String(t).split('/');
          return { provider: provider(ctx, p), model: m.join('/') };
        });
        if (!targets.length) return sendJson(400, { error: 'no usable provider/model to benchmark' });
        const id = randomBytes(8).toString('hex');
        /** @type {{ id: string, state: string, done: number, total: number, summary: any, error: string | null }} */
        const job = { id, state: 'running', done: 0, total: targets.length * TASKS.length, summary: null, error: null };
        jobs.set(id, job);
        runBenchmark(targets, { record: (x) => ctx.store.append('bench', x), onProgress: () => { job.done += 1; } })
          .then((r) => { job.state = 'done'; job.summary = r.summary; }, (e) => { job.state = 'failed'; job.error = String(e?.message ?? e); });
        return sendJson(202, job);
      }
      if (req.method === 'GET' && parts[1] === 'jobs' && jobs.has(parts[2])) return sendJson(200, jobs.get(parts[2]));
      return sendJson(404, { error: 'not found' });
    } catch (err) {
      return sendJson(400, { error: err instanceof Error ? err.message : String(err) });
    }
  });
  return { server, token };
}

if (process.argv[1] && realpathSync(process.argv[1]) === realpathSync(fileURLToPath(import.meta.url))) {
  const r = await main(process.argv.slice(2));
  process.stdout.write(r.stdout);
  process.stderr.write(r.stderr);
  process.exitCode = r.code;
}
