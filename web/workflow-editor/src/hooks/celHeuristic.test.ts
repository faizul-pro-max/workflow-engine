import { describe, expect, it } from 'vitest';
import { celHeuristic } from './celHeuristic';

describe('celHeuristic', () => {
  it.each([
    'doc.has_invoice == true && doc.has_bol == true',
    'invoice.amount <= 100000 || doc.hs_verified == true',
    'actor.roles.exists(r, r == "lead")',
    "doc.name == 'a(b' && [1, 2].size() == 2",
    'has(doc.x) ? doc.x > 1 : false',
    '{"a": 1}["a"] == 1',
  ])('accepts %s', (expr) => {
    expect(celHeuristic(expr)).toEqual([]);
  });

  it('reports a trailing operator', () => {
    expect(celHeuristic('doc.has_invoice ==')).toEqual([
      { message: "expression ends with operator '=='", line: 1, column: 17 },
    ]);
    expect(celHeuristic('a &&   ')[0]?.message).toMatch(/&&/);
  });

  it('reports unbalanced brackets with positions', () => {
    expect(celHeuristic('(a == b')).toEqual([{ message: "unclosed '('", line: 1, column: 1 }]);
    expect(celHeuristic('a == b)')[0]).toMatchObject({ message: "unexpected ')'", column: 7 });
    expect(celHeuristic('[1, 2}')[0]?.message).toBe("unexpected '}'");
    expect(celHeuristic('a &&\n  (b').at(-1)).toEqual({ message: "unclosed '('", line: 2, column: 3 });
  });

  it('reports unterminated strings', () => {
    expect(celHeuristic('doc.x == "abc')).toEqual([{ message: 'unterminated string literal', line: 1, column: 10 }]);
    expect(celHeuristic('doc.x == "a\\"b"')).toEqual([]);
  });
});
