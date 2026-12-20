#!/usr/bin/env node
// @ts-check
// NORDbrise Central AI Manager (Phase 2). The founder's own tool: refused when HARNESS_AUTONOMOUS=1.
// State lives in ~/.nordbrise-harness/central (or NORDBRISE_MANAGER_DIR), never in a project.
//
//   node bin/manager.mjs passwd                       set the Control Center passphrase (asked twice, hidden; or one line on stdin)
//   node bin/manager.mjs serve [--port <n>]           Control Center on 127.0.0.1 (default port 4780)
//   node bin/manager.mjs demo [--serve] [--port <n>] [--live]
//                                                     two demo projects in a temp dir; without --serve the full
//                                                     workflow runs offline and prints the report
//   node bin/manager.mjs project add --name <n> --path <abs> [--description <d>] [--id <id>]
//                                    [--allow <class>=<mode>]… [--check <name>=<command>]…
//   node bin/manager.mjs project list | show <id> | pause <id> | resume <id> | remove <id> --confirm <id>
//   node bin/manager.mjs project set <id> <class>=<mode>…        change permissions (invalidates open approvals)
//   node bin/manager.mjs access                       what the manager may do, per project
//   node bin/manager.mjs chat "<text>" [--conversation <id>] [--wait]
//   node bin/manager.mjs tasks | task <id> | task cancel|pause|resume|retry <id>
//   node bin/manager.mjs approvals | approve <id> | reject <id> | changes <id> --comment <c> | decide <id> <decision> [--comment <c>]
//   node bin/manager.mjs memory [<query>] | remember --scope global|project [--project <id>] --text <t>
//   node bin/manager.mjs memory correct <id> --text <t> | memory forget <id>
//   node bin/manager.mjs runners | providers | providers check <name> | run | stop-all | logs [--type <prefix>]
import { createInterface } from 'node:readline';
import { realpathSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { randomBytes } from 'node:crypto';
import { accessText, chat, decideUnderPolicy, overview, openManager, checkAccount } from '../lib/manager/central.mjs';
import { hasPassphrase, setPassphrase } from '../lib/manager/auth.mjs';
import { createManagerServer } from '../lib/manager/server.mjs';
import { correct, forget, remember, search } from '../lib/manager/memory.mjs';
import { editProject, listProjects, registerProject, removeProject, setProjectStatus } from '../lib/manager/registry.mjs';
import { children } from '../lib/manager/tasks.mjs';
import { openStore } from '../lib/store.mjs';

const USAGE = 'usage: manager.mjs passwd|serve|demo|project|access|chat|tasks|task|approvals|approve|reject|changes|decide|memory|remember|runners|providers|run|stop-all|logs (see the header of bin/manager.mjs)';
const json = (/** @type {unknown} */ v) => `${JSON.stringify(v, null, 2)}\n`;

/** @param {string[]} rest @param {string[]} multi @param {string[]} bool */
function flags(rest, multi = [], bool = []) {
  /** @type {Record<string, any>} */
  const f = {};
  /** @type {string[]} */
  const pos = [];
  for (let i = 0; i < rest.length; i += 1) {
    const k = rest[i];
    if (!k.startsWith('--')) { pos.push(k); continue; }
    const name = k.slice(2);
    if (bool.includes(name)) { f[name] = true; continue; }
    const v = rest[i + 1];
    if (v === undefined || v.startsWith('--')) throw new Error(`${k} needs a value`);
    i += 1;
    if (multi.includes(name)) (f[name] ??= []).push(v); else f[name] = v;
  }
  return { f, pos };
}

/** @param {string[] | undefined} list @param {string} what */
function pairs(list, what) {
  return (list ?? []).map((x) => {
    const i = x.indexOf('=');
    if (i < 1) throw new Error(`${what} must look like name=value`);
    return [x.slice(0, i), x.slice(i + 1)];
  });
}

/** Reads a hidden line from the terminal, or one line from stdin when it is not a terminal. @param {string} prompt */
function readSecret(prompt) {
  return new Promise((resolve, reject) => {
    const input = process.stdin;
    if (!input.isTTY) {
      let buf = '';
      input.setEncoding('utf8');
      input.on('data', (c) => { buf += c; });
      input.on('end', () => resolve(buf.split('\n')[0].replace(/\r$/, '')));
      input.on('error', reject);
      return;
    }
    process.stderr.write(prompt);
    const rl = createInterface({ input, output: process.stderr, terminal: true });
    // @ts-ignore: mute the echo of the typed characters
    rl._writeToOutput = () => {};
    rl.question('', (a) => { rl.close(); process.stderr.write('\n'); resolve(a); });
  });
}

/** One line per task, indented by level. @param {any} mgr */
function taskTree(mgr) {
  const all = mgr.repo.collection('tasks').list();
  /** @type {string[]} */
  const out = [];
  /** @param {any} t @param {number} d */
  const walk = (t, d) => {
    out.push(`${'  '.repeat(d)}${t.id}  [${t.status}]${t.verification?.status && t.verification.status !== 'none' ? ` (${t.verification.status})` : ''}  ${t.title}${t.assignedSpecialist ? `  → ${t.assignedSpecialist}` : ''}${t.blockedReason ? `  (${t.blockedReason})` : ''}`);
    for (const c of all.filter((/** @type {any} */ x) => x.parentId === t.id)) walk(c, d + 1);
  };
  for (const t of all.filter((/** @type {any} */ x) => !x.parentId).reverse()) walk(t, 0);
  return out.length ? `${out.join('\n')}\n` : 'no tasks\n';
}

/** @param {any} srv @param {number} port @param {(s: string) => void} [onListen] */
async function listen(srv, port, onListen) {
  await new Promise((r) => srv.server.listen(port, '127.0.0.1', () => r(undefined)));
  const addr = /** @type {any} */ (srv.server.address());
  srv.startLoop();
  onListen?.(`http://127.0.0.1:${addr.port}/`);
  return await new Promise((r) => srv.server.on('close', () => { srv.stopLoop(); r({ code: 0, stdout: '', stderr: '' }); }));
}

/**
 * @param {string[]} argv
 * @param {{ env?: Record<string, string | undefined>, factories?: any, readSecret?: (p: string) => Promise<string>, listen?: (srv: any) => void, log?: (s: string) => void }} [deps]
 * @returns {Promise<{ code: number, stdout: string, stderr: string }>}
 */
export async function main(argv, deps = {}) {
  const env = deps.env ?? process.env;
  const log = deps.log ?? ((/** @type {string} */ s) => process.stderr.write(`${s}\n`));
  const [cmd, ...rest] = argv;
  if (!cmd || cmd === 'help' || cmd === '--help') return { code: 0, stdout: `${USAGE}\n`, stderr: '' };
  if (env.HARNESS_AUTONOMOUS === '1') return { code: 2, stdout: '', stderr: 'manager.mjs: the Central AI Manager is the founder\'s tool and never runs in autonomous runs\n' };
  const ask = deps.readSecret ?? readSecret;
  try {
    if (cmd === 'demo') {
      const { f } = flags(rest, [], ['serve', 'live']);
      const { setupDemo, runDemo, DEMO_MESSAGE } = await import('../lib/manager/demo.mjs');
      if (!f.serve) {
        const r = await runDemo({ live: Boolean(f.live), env: f.live ? env : undefined, factories: deps.factories, log });
        return { code: r.objective?.status === 'completed' ? 0 : 1, stdout: `${r.report}\n`, stderr: `Demo state (temporary): ${r.root}\n` };
      }
      const { mgr, root } = await setupDemo({ live: Boolean(f.live), env: f.live ? env : undefined, factories: deps.factories, log });
      const pass = `demo-${randomBytes(9).toString('base64url')}`;
      await setPassphrase(mgr.dir, pass);
      const srv = createManagerServer(mgr, { tickMs: 1000 });
      deps.listen?.(srv);
      return await listen(srv, f.port === undefined ? 4780 : Number(f.port), (u) => log(`Demo Control Center: ${u}\nDemo passphrase (only for this temporary demo): ${pass}\nAsk in "Zentrale": ${DEMO_MESSAGE}\nDemo state: ${root}\nStop with Ctrl+C.`));
    }

    const mgr = openManager({ env, factories: deps.factories });
    const reg = { by: 'user', env, centralDir: mgr.dir };
    const by = 'user';
    switch (cmd) {
      case 'passwd': {
        const a = await ask('New passphrase (min. 12 characters): ');
        if (process.stdin.isTTY && !deps.readSecret) {
          const b = await ask('Repeat: ');
          if (a !== b) throw new Error('the two entries differ');
        }
        await setPassphrase(mgr.dir, a);
        mgr.repo.record('auth.passphrase-set', { by });
        return { code: 0, stdout: '', stderr: 'passphrase set (stored as an scrypt hash, 0600). Running servers keep their sessions until restart.\n' };
      }
      case 'serve': {
        const { f } = flags(rest);
        if (!hasPassphrase(mgr.dir)) throw new Error('set a passphrase first: node bin/manager.mjs passwd');
        const port = f.port === undefined ? 4780 : Number(f.port);
        if (!Number.isInteger(port) || port < 0 || port > 65535) throw new Error('--port must be 0..65535');
        const srv = createManagerServer(mgr);
        deps.listen?.(srv);
        return await listen(srv, port, (u) => log(`Control Center: ${u}  (only on this machine; log in with your passphrase; stop with Ctrl+C)`));
      }
      case 'project': {
        const [sub, ...r2] = rest;
        const { f, pos } = flags(r2, ['allow', 'check']);
        if (sub === 'add') {
          const permissions = Object.fromEntries(pairs(f.allow, '--allow'));
          const checks = pairs(f.check, '--check').map(([name, command]) => ({ name, command }));
          const p = registerProject(mgr.repo, { name: f.name, id: f.id, path: f.path, description: f.description, permissions, managerConfig: checks.length ? { checks } : undefined }, reg);
          return { code: 0, stdout: json(p), stderr: Object.keys(permissions).length ? '' : 'registered read-only; grant more with: project set <id> <class>=<mode>\n' };
        }
        if (sub === 'list') return { code: 0, stdout: json(listProjects(mgr.repo).map((p) => ({ id: p.id, name: p.name, status: p.status, location: p.location, permissions: p.permissions }))), stderr: '' };
        const id = pos[0];
        if (!id) throw new Error('give the project id');
        if (sub === 'show') { const p = mgr.repo.collection('projects').get(id); if (!p) throw new Error(`project ${id} not found`); return { code: 0, stdout: json(p), stderr: '' }; }
        if (sub === 'pause') return { code: 0, stdout: json(setProjectStatus(mgr.repo, id, 'paused', { by })), stderr: '' };
        if (sub === 'resume') return { code: 0, stdout: json(setProjectStatus(mgr.repo, id, 'active', { by })), stderr: '' };
        if (sub === 'remove') {
          if (f.confirm !== id) throw new Error(`removing needs --confirm ${id} (files in the project stay untouched)`);
          return { code: 0, stdout: json(removeProject(mgr.repo, id, { by })), stderr: '' };
        }
        if (sub === 'set') return { code: 0, stdout: json(editProject(mgr.repo, id, { permissions: Object.fromEntries(pairs(pos.slice(1), 'permission')) }, reg)), stderr: 'open approvals of this project were invalidated if a permission changed\n' };
        throw new Error('project add|list|show|pause|resume|remove|set');
      }
      case 'access': return { code: 0, stdout: `${accessText(mgr)}\n`, stderr: '' };
      case 'chat': {
        const { f, pos } = flags(rest, [], ['wait']);
        const r = await chat(mgr, pos.join(' '), { conversationId: f.conversation, by });
        let out = `${r.reply}\n`;
        if (f.wait && r.objectiveId) {
          await mgr.scheduler.runUntilIdle();
          const obj = mgr.repo.collection('tasks').get(r.objectiveId);
          out += obj?.result?.report ? `\n${obj.result.report}\n` : `\nObjective ${r.objectiveId}: ${obj?.status}${obj?.status === 'running' ? ' (waiting for approvals: see "approvals")' : ''}\n`;
        }
        return { code: 0, stdout: out, stderr: `conversation ${r.conversationId}\n` };
      }
      case 'tasks': return { code: 0, stdout: taskTree(mgr), stderr: '' };
      case 'task': {
        const [a, id] = rest;
        if (['cancel', 'pause', 'resume', 'retry'].includes(a)) return { code: 0, stdout: json({ changed: mgr.scheduler[a](id, { by }) }), stderr: '' };
        const t = mgr.repo.collection('tasks').get(a);
        if (!t) throw new Error(`task ${a} not found`);
        return { code: 0, stdout: json({ task: t, children: children(mgr.repo, a).map((c) => ({ id: c.id, status: c.status, title: c.title })), executions: mgr.repo.collection('executions').list((e) => e.taskId === a) }), stderr: '' };
      }
      case 'approvals': return { code: 0, stdout: json(overview(mgr).approvals.filter((/** @type {any} */ a) => a.status === 'pending').map((/** @type {any} */ a) => ({ id: a.id, what: a.explanation.what, command: a.explanation.command, project: a.explanation.project, systems: a.explanation.systems, cost: a.explanation.cost, reversible: a.explanation.reversible, expiresAt: a.expiresAt }))), stderr: '' };
      case 'approve': case 'reject': case 'changes': case 'decide': {
        const { f, pos } = flags(rest);
        const decision = cmd === 'decide' ? pos[1] : { approve: 'approve', reject: 'reject', changes: 'request_changes' }[cmd];
        const r = decideUnderPolicy(mgr, pos[0], String(decision), { by, comment: f.comment });
        // Only the decision is recorded here; "run" or a running "serve" carries the work out (a
        // job started by this short-lived command would be cut off when it exits).
        return { code: 0, stdout: json({ id: r.id, status: r.status }), stderr: r.status === 'approved' ? 'approved; the work runs with "run" or in a running "serve"\n' : '' };
      }
      case 'memory': {
        const [sub, ...r2] = rest;
        const { f, pos } = flags(r2);
        if (sub === 'correct') return { code: 0, stdout: json(correct(mgr.repo, pos[0], String(f.text ?? ''))), stderr: '' };
        if (sub === 'forget') return { code: 0, stdout: json(forget(mgr.repo, pos[0])), stderr: '' };
        return { code: 0, stdout: json(search(mgr.repo, { role: 'user' }, rest.join(' '), { limit: 50 }).map((m) => ({ id: m.id, scope: m.scope, projectId: m.projectId, kind: m.kind, text: m.text, source: m.source }))), stderr: '' };
      }
      case 'remember': {
        const { f } = flags(rest);
        const scope = f.scope ?? (f.project ? 'project' : 'global');
        return { code: 0, stdout: json(remember(mgr.repo, { role: 'user' }, { scope, projectId: f.project ?? null, kind: f.kind ?? (scope === 'global' ? 'preference' : 'note'), text: String(f.text ?? ''), source: 'user', confidence: 'confirmed' })), stderr: '' };
      }
      case 'runners': return { code: 0, stdout: json(mgr.runners.map((/** @type {any} */ r) => r.describe())), stderr: '' };
      case 'providers': {
        if (rest[0] === 'check') return { code: 0, stdout: json(await checkAccount(mgr.settings.ai, rest[1], { env, store: openStore(mgr.repo.dir), factories: deps.factories })), stderr: '' };
        return { code: 0, stdout: json(overview(mgr).providers.map((/** @type {any} */ p) => ({ name: p.name, enabled: p.enabled, usable: p.usable, authMethod: p.authMethod, auth: p.auth, billing: p.billingNote, rateLimitedUntil: p.rateLimitedUntil, reasons: p.reasons }))), stderr: '' };
      }
      case 'run': await mgr.scheduler.runUntilIdle(); return { code: 0, stdout: taskTree(mgr), stderr: '' };
      case 'stop-all': return { code: 0, stdout: json({ cancelled: mgr.scheduler.stopAll({ by }) }), stderr: '' };
      case 'logs': {
        const { f } = flags(rest);
        return { code: 0, stdout: `${mgr.repo.events({ type: f.type ? new RegExp(`^${String(f.type).replace(/[^a-z._-]/gi, '')}`) : undefined, limit: Number(f.limit ?? 100) }).map((r) => JSON.stringify(r)).join('\n')}\n`, stderr: '' };
      }
      default: return { code: 2, stdout: '', stderr: `${USAGE}\n` };
    }
  } catch (err) {
    return { code: 1, stdout: '', stderr: `manager.mjs: ${err instanceof Error ? err.message : String(err)}\n` };
  }
}

if (process.argv[1] && realpathSync(process.argv[1]) === realpathSync(fileURLToPath(import.meta.url))) {
  const r = await main(process.argv.slice(2));
  process.stdout.write(r.stdout);
  process.stderr.write(r.stderr);
  process.exitCode = r.code;
}
