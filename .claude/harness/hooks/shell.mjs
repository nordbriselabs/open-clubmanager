// @ts-check
/**
 * Shell parsing for the guard hook. It is a conservative tokenizer, not a full shell parser: it
 * reports every construct the guard does not allow (expansions, subshells, background jobs,
 * heredocs) so that the guard can deny the whole command.
 */

/**
 * @typedef {object} Segment
 * @property {string[]} words words with quotes removed, without redirections
 * @property {string} raw the segment text
 * @property {{ fd: string, op: string, target: string }[]} redirects
 * @property {boolean} piped the segment reads the output of a `|`
 */

/**
 * Splits a command into segments at unquoted `;`, `&&`, `||`, `|` and newlines. Drops comments
 * and records redirections with their file descriptor.
 * @param {string} command
 * @returns {{ segments: Segment[], expansions: string[], heredoc: boolean, subshell: boolean, background: boolean }}
 */
export function parseCommand(command) {
  const text = command; // the guard denies backslashes before parsing, so there is no line continuation
  /** @type {Segment[]} */
  const segments = [];
  /** @type {string[]} */
  const expansions = [];
  let heredoc = false;
  let subshell = false;
  let background = false;
  /** @type {string[]} */
  let words = [];
  let word = '';
  let inWord = false;
  let quotedWord = false;
  let raw = '';
  /** @type {string | null} */
  let quote = null;
  /** @type {{ fd: string, op: string, target: string }[]} */
  let redirects = [];
  let piped = false;
  /** @type {{ fd: string, op: string } | null} */
  let redirect = null; // waiting for its target word

  /** Records the `$…` token at `i` (outside single quotes). @param {number} i */
  const expansion = (i) => {
    const match = /^\$(\{[^}]*\}?|[A-Za-z_][A-Za-z0-9_]*|.)?/.exec(text.slice(i));
    expansions.push(match ? match[0] : '$');
  };
  const endWord = () => {
    if (inWord) {
      if (redirect) {
        redirects.push({ ...redirect, target: word });
        redirect = null;
      } else words.push(word);
    }
    word = '';
    inWord = false;
    quotedWord = false;
  };
  const endSegment = (nextPiped = false) => {
    endWord();
    if (redirect) redirects.push({ ...redirect, target: '' });
    if (words.length > 0 || redirects.length > 0) segments.push({ words, raw: raw.trim(), redirects, piped });
    words = [];
    raw = '';
    redirects = [];
    redirect = null;
    piped = nextPiped;
  };

  for (let i = 0; i < text.length; i += 1) {
    const c = text[i];
    if (quote) {
      raw += c;
      if (c === quote) quote = null;
      else if (c === '\\' && quote === '"' && i + 1 < text.length) {
        word += text[i + 1];
        raw += text[i + 1];
        i += 1;
      } else {
        if (c === '$' && quote === '"') expansion(i);
        word += c;
      }
      continue;
    }
    if (c === "'" || c === '"') {
      quote = c;
      inWord = true;
      quotedWord = true;
      raw += c;
      continue;
    }
    if (c === '\\' && i + 1 < text.length) {
      word += text[i + 1];
      raw += c + text[i + 1];
      inWord = true;
      quotedWord = true;
      i += 1;
      continue;
    }
    if (c === '#' && !inWord) {
      while (i + 1 < text.length && text[i + 1] !== '\n') i += 1;
      continue;
    }
    if (c === '$') expansion(i);
    if (c === '<' || c === '>' || (c === '&' && text[i + 1] === '>')) {
      let fd = '';
      if (inWord && !quotedWord && /^\d+$/.test(word)) {
        fd = word;
        word = '';
        inWord = false;
      } else endWord();
      let op = c;
      while (i + 1 < text.length && /[<>&|-]/.test(text[i + 1])) op += text[++i];
      if (op.startsWith('<<')) heredoc = true;
      raw += op;
      redirect = { fd, op };
      continue;
    }
    if (c === '\n' || c === ';') {
      endSegment();
      continue;
    }
    if (c === '|') {
      if (text[i + 1] === '|') {
        endSegment();
        i += 1;
      } else {
        endSegment(true);
        if (text[i + 1] === '&') i += 1;
      }
      continue;
    }
    if (c === '&') {
      if (text[i + 1] === '&') i += 1;
      else background = true;
      endSegment();
      continue;
    }
    if (c === '(' || c === ')') {
      subshell = true;
      endSegment();
      continue;
    }
    if (c === ' ' || c === '\t') {
      endWord();
      raw += c;
      continue;
    }
    word += c;
    inWord = true;
    raw += c;
  }
  endSegment();
  return { segments, expansions, heredoc, subshell, background };
}

/** @param {string} command @returns {Segment[]} */
export const splitCommand = (command) => parseCommand(command).segments;
