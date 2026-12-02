import type { CelIssue } from '../types/workflow';

const PAIRS: Record<string, string> = { ')': '(', ']': '[', '}': '{' };
const TRAILING_OPERATORS = ['&&', '||', '==', '!=', '<=', '>=', '<', '>', '+', '-', '*', '/', '%', '!', '?', ':', '.', ',', ' in'];

function lineCol(text: string, index: number): { line: number; column: number } {
  const before = text.slice(0, index);
  const line = before.split('\n').length;
  const column = index - before.lastIndexOf('\n');
  return { line, column };
}

/**
 * Instant, offline sanity check for CEL expressions. It is deliberately tiny and
 * only reports obvious mistakes as warnings: unbalanced brackets, unterminated
 * string literals and a trailing binary operator. The backend's cel-go check is
 * authoritative.
 */
export function celHeuristic(expression: string): CelIssue[] {
  const issues: CelIssue[] = [];
  const stack: { ch: string; index: number }[] = [];
  let quote: { ch: string; index: number; triple: boolean } | null = null;

  for (let i = 0; i < expression.length; i++) {
    const ch = expression[i] as string;
    if (quote) {
      if (ch === '\\') {
        i++;
        continue;
      }
      if (quote.triple) {
        if (expression.startsWith(quote.ch.repeat(3), i)) {
          quote = null;
          i += 2;
        }
      } else if (ch === quote.ch) {
        quote = null;
      } else if (ch === '\n') {
        issues.push({ message: 'unterminated string literal', ...lineCol(expression, quote.index) });
        quote = null;
      }
      continue;
    }
    if (ch === '"' || ch === "'") {
      const triple = expression.startsWith(ch.repeat(3), i);
      quote = { ch, index: i, triple };
      if (triple) i += 2;
      continue;
    }
    if (ch === '(' || ch === '[' || ch === '{') {
      stack.push({ ch, index: i });
    } else if (ch in PAIRS) {
      const top = stack.pop();
      if (!top || top.ch !== PAIRS[ch]) {
        issues.push({ message: `unexpected '${ch}'`, ...lineCol(expression, i) });
        if (top) stack.push(top);
      }
    }
  }
  if (quote) issues.push({ message: 'unterminated string literal', ...lineCol(expression, quote.index) });
  for (const open of stack) issues.push({ message: `unclosed '${open.ch}'`, ...lineCol(expression, open.index) });

  const trimmed = expression.trimEnd();
  if (trimmed !== '' && !quote) {
    const op = TRAILING_OPERATORS.find((o) => trimmed.endsWith(o));
    if (op) {
      issues.push({
        message: `expression ends with operator '${op.trim()}'`,
        ...lineCol(expression, trimmed.length - op.trim().length),
      });
    }
  }
  return issues;
}
