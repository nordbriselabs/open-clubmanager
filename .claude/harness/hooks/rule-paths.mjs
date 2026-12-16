// @ts-check
/**
 * Rule files that agents never change (plan → Global Constraints). Shared by the guard hook and
 * the CI guardrails check. Paths are relative to the project root, with `/` separators. Every
 * entry matches at any depth and case-insensitively (controller ruling R5).
 */
import path from 'node:path';

const RULE_PATHS = [
  /(^|\/)CLAUDE\.md$/i,
  /(^|\/)LEITLINIE\.md$/i,
  /(^|\/)\.claude(\/|$)/i,
  /(^|\/)\.github(\/|$)/i,
  // LICENSE*, LICENCE*, NOTICE*: the bare name or the name followed by . - _ (LICENSE.txt,
  // LICENSE-MIT, NOTICE.md), so that code such as LicenseCheck.ts or NoticeBanner.tsx stays editable.
  /(^|\/)LICEN[CS]E([._-][^/]*)?$/i,
  /(^|\/)NOTICE([._-][^/]*)?$/i,
  /(^|\/)CODEOWNERS$/i,
  /(^|\/)app\.json$/i,
  /(^|\/)app\.config\.[^/]+$/i,
  /(^|\/)eas\.json$/i,
  /(^|\/)src-tauri\/tauri\.conf\.json$/i,
  /(^|\/)\.mcp\.json$/i,
];

/** @param {string} relPath @returns {boolean} */
export function isRulePath(relPath) {
  const normalized = path.posix.normalize(relPath).replace(/^(\.\/)+/, '');
  return RULE_PATHS.some((pattern) => pattern.test(normalized));
}
