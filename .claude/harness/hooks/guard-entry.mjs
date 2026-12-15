#!/usr/bin/env node
// @ts-check
/**
 * The hook command target (bin/install.mjs). Loads guard.mjs and runs it; if loading or running
 * throws for any reason, the call is blocked with exit 2 (fail closed). Claude Code treats other
 * non-zero exit codes, such as node's 1 for an uncaught error, as non-blocking.
 */
try {
  const { runHook } = await import('./guard.mjs');
  process.exitCode = runHook() === 0 ? 0 : 2;
} catch {
  process.stderr.write('Blocked by the harness guard: the guard could not run; nothing ran. Check .claude/harness/hooks.\n');
  process.exitCode = 2;
}
