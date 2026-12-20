import { readFileSync, readdirSync, existsSync, statSync } from 'node:fs';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';

const REGELN_MAX = 199; // regeln.md < 200 lines
const PROMPT_MAX = 119; // agents/* and skills/*/SKILL.md < 120 lines
const PROJECT_CLAUDE_MD_MAX = 80;

function countLines(file) {
  const text = readFileSync(file, 'utf8');
  if (text === '') return 0;
  const newlines = text.split('\n').length - 1;
  return text.endsWith('\n') ? newlines : newlines + 1;
}

function listFiles(dir) {
  if (!existsSync(dir)) return [];
  return readdirSync(dir)
    .map((name) => join(dir, name))
    .filter((p) => statSync(p).isFile());
}

export function checkSize(root) {
  const targets = [];
  const regeln = join(root, 'regeln.md');
  if (existsSync(regeln)) targets.push([regeln, 'regeln.md', REGELN_MAX]);
  for (const f of listFiles(join(root, 'agents'))) {
    targets.push([f, `agents/${f.split('/').pop()}`, PROMPT_MAX]);
  }
  const skillsDir = join(root, 'skills');
  if (existsSync(skillsDir)) {
    for (const name of readdirSync(skillsDir).sort()) {
      const f = join(skillsDir, name, 'SKILL.md');
      if (existsSync(f)) targets.push([f, `skills/${name}/SKILL.md`, PROMPT_MAX]);
    }
  }
  const violations = [];
  for (const [path, file, max] of targets) {
    const lines = countLines(path);
    if (lines > max) violations.push({ file, lines, max });
  }
  return violations;
}

export function checkProjectClaudeMd(file) {
  return countLines(file) <= PROJECT_CLAUDE_MD_MAX;
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const root = process.argv[2] ?? '.';
  const violations = checkSize(root);
  for (const v of violations) {
    console.error(`${v.file}: ${v.lines} lines (max ${v.max})`);
  }
  process.exit(violations.length ? 1 : 0);
}
