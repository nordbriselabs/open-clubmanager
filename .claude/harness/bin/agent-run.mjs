#!/usr/bin/env node
// @ts-check
// Runs one harness agent on the generic runtime with whatever provider the router (or an
// explicit, policy-checked override) picks. Run from the project root:
//
//   node .claude/harness/bin/agent-run.mjs <agent> --task-file /tmp/<file> [--title <t>] [--label <l>]…
//        [--category <c>] [--provider <p>] [--model <m>] [--json]
//
// The agent prompt is the same file Claude Code uses (.claude/agents/<agent>.md). Tools come from
// the agent's frontmatter, narrowed by the config, and every write or command passes the harness
// guard. Prints the agent's final report; --json prints a summary object instead. Exit 0 done,
// 1 failed or refused, 2 usage.
import { randomUUID } from 'node:crypto';
import { existsSync, readFileSync, realpathSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { explainRoute, openContext, provider } from '../lib/control.mjs';
import { classifyError, redact } from '../lib/providers/base.mjs';
import { keyVars } from '../lib/providers/index.mjs';
import { loadInstructions } from '../lib/instructions.mjs';
import { loadAgent, runAgent } from '../lib/runtime.mjs';
import { agentToolNames, createToolbox } from '../lib/tools.mjs';

const USAGE = 'usage: agent-run.mjs <agent> --task-file <file in the temp dir> [--title <t>] [--label <l>]... [--category <c>] [--provider <p>] [--model <m>] [--json]';

/** @param {string[]} argv */
export function parseArgs(argv) {
  const [agent, ...rest] = argv;
  if (!agent || agent.startsWith('-')) return null;
  /** @type {{ agent: string, taskFile?: string, title?: string, labels: string[], category?: string, provider?: string, model?: string, json: boolean }} */
  const a = { agent, labels: [], json: false };
  for (let i = 0; i < rest.length; i += 1) {
    const k = rest[i];
    const v = rest[i + 1];
    if (k === '--json') { a.json = true; continue; }
    if (v === undefined || v.startsWith('--')) return null;
    i += 1;
    if (k === '--task-file') a.taskFile = v;
    else if (k === '--title') a.title = v;
    else if (k === '--label') a.labels.push(v);
    else if (k === '--category') a.category = v;
    else if (k === '--provider') a.provider = v;
    else if (k === '--model') a.model = v;
    else return null;
  }
  return a.taskFile ? a : null;
}

/** Appends the project instructions to the agent prompt. @param {string} body @param {string} rules */
function withInstructions(body, rules) {
  return rules ? `${body}\n\n# Project instructions\n\n${rules}` : body;
}

/** Task files come only from the temp directory (like gh-write body files). @param {string} file */
function readTask(file) {
  const abs = path.resolve(file);
  const roots = [tmpdir(), '/tmp'].map((r) => (existsSync(r) ? realpathSync(r) : r));
  const real = existsSync(abs) ? realpathSync(abs) : abs;
  if (!roots.some((r) => real.startsWith(`${r}${path.sep}`))) throw new Error('the task file must be in the temp directory');
  return readFileSync(real, 'utf8');
}

/**
 * @param {string[]} argv
 * @param {{ projectDir?: string, env?: Record<string, string | undefined>, contextDeps?: any, guardDeps?: any, readTask?: (f: string) => string }} [deps]
 */
export async function main(argv, deps = {}) {
  const args = parseArgs(argv);
  if (!args) return { code: 2, stdout: '', stderr: `${USAGE}\n` };
  const projectDir = deps.projectDir ?? process.cwd();
  const env = deps.env ?? process.env;
  /** @type {any} */
  let ctx;
  const runId = randomUUID();
  try {
    ctx = openContext(projectDir, { ...deps.contextDeps, env });
    // Every process of an autonomous run can read the environment (/proc/<pid>/environ, scripts the
    // agent writes): a provider key there is exposed to the agents. Refuse instead of using it.
    const exposed = env.HARNESS_AUTONOMOUS === '1' ? keyVars(ctx.config).filter((k) => env[k]) : [];
    if (exposed.length) throw new Error(`${exposed.join(', ')} is set in an autonomous run, where every agent can read it; remove it from the environment (see docs/ai-layer.md, section 4)`);
    const task = (deps.readTask ?? readTask)(args.taskFile ?? '');
    const agent = loadAgent(projectDir, args.agent);
    const decision = explainRoute(ctx, {
      agent: args.agent, title: args.title, labels: args.labels, category: args.category,
      override: { runtime: 'generic', provider: args.provider, model: args.model },
    });
    const candidates = [{ provider: decision.provider, model: decision.model }, ...decision.fallbacks]
      .map((c) => ({ provider: provider(ctx, c.provider), model: c.model }));
    const agentCfg = ctx.config.agents[args.agent];
    const toolbox = createToolbox({
      projectDir, allowed: agentToolNames(agent, agentCfg?.tools), env, keyVars: keyVars(ctx.config),
      audit: (r) => ctx.store.append('audit', r), approve: null, maxOutput: ctx.config.limits.toolOutputChars,
      guardDeps: deps.guardDeps, agent: args.agent, runId,
    });
    const instructions = loadInstructions(projectDir);
    const base = { runId, agent: args.agent, category: decision.task.category, runtime: 'generic' };
    ctx.store.append('runs', { event: 'start', ...base, provider: decision.provider, model: decision.model, reasons: decision.reasons,
      instructions: instructions.sources.map((x) => x.file), instructionWarnings: instructions.warnings });
    const t0 = Date.now();
    const signal = AbortSignal.timeout(agentCfg?.timeoutMs ?? ctx.config.limits.taskTimeoutMs);
    let r;
    try {
      r = await runAgent({
        candidates, system: withInstructions(agent.body, instructions.text), task, toolbox, signal,
        maxTurns: agentCfg?.maxTurns ?? ctx.config.limits.maxTurns, maxRetries: ctx.config.routing.fallback.maxRetries,
        onEvent: (e) => { if (e.type === 'turn' || e.type === 'fallback') ctx.store.recordHealth(e.provider ?? e.to?.split('/')[0], { ok: true }); },
      });
    } catch (err) {
      const e = classifyError(err);
      ctx.store.recordHealth(e.provider ?? decision.provider, { ok: false, kind: e.kind, message: e.message });
      ctx.store.append('runs', { event: 'end', ...base, provider: decision.provider, model: decision.model, ok: false, failureKind: e.kind, durationMs: Date.now() - t0 });
      throw e;
    }
    const end = { event: 'end', ...base, provider: r.provider, model: r.model, ok: r.ok, durationMs: Date.now() - t0, turns: r.turns, toolCalls: r.toolCalls, toolErrors: r.toolErrors,
      invalidActions: r.invalidActions, retries: r.retries, fallbacks: r.fallbacks, inputTokens: r.usage.inputTokens, outputTokens: r.usage.outputTokens, costUsd: r.usage.costUsd, costBasis: r.usage.costBasis,
      ...(r.ok ? {} : { failureKind: r.stopReason }) };
    ctx.store.append('runs', end);
    const final = redact(r.final);
    const summary = { ...end, final, route: { reasons: decision.reasons } };
    return { code: r.ok ? 0 : 1, stdout: args.json ? `${JSON.stringify(summary, null, 2)}\n` : `${final}\n`, stderr: instructions.warnings.map((w) => `agent-run: ${w}\n`).join('') + (r.ok ? '' : `agent-run: ${args.agent} stopped (${r.stopReason})\n`) };
  } catch (err) {
    const msg = err instanceof Error ? err.message : String(err);
    return { code: 1, stdout: '', stderr: `agent-run: ${msg}\n` };
  }
}

if (process.argv[1] && realpathSync(process.argv[1]) === realpathSync(fileURLToPath(import.meta.url))) {
  const r = await main(process.argv.slice(2));
  process.stdout.write(r.stdout);
  process.stderr.write(r.stderr);
  process.exitCode = r.code;
}
