import { describe, expect, it } from 'vitest';
import customs from '../fixtures/customs_clearance.json';
import type { WorkflowDefinition } from '../types/workflow';
import { checkDefinition, issueTarget, IssueCode } from './graphChecks';

const fixture = customs as WorkflowDefinition;
const base = (): WorkflowDefinition => structuredClone(fixture);

function codes(def: WorkflowDefinition) {
  return checkDefinition(def).map((i) => `${i.severity}:${i.code}@${i.path}`);
}

describe('graphChecks', () => {
  it('reports no issues for the customs example', () => {
    expect(checkDefinition(base())).toEqual([]);
  });

  const cases: [string, (d: WorkflowDefinition) => void, string][] = [
    ['empty workflow id', (d) => (d.workflow_id = ''), `error:${IssueCode.EmptyWorkflowID}@workflow_id`],
    ['invalid workflow id', (d) => (d.workflow_id = 'has space'), `error:${IssueCode.InvalidID}@workflow_id`],
    ['invalid state id', (d) => (d.states[3]!.id = 'bad/id'), `error:${IssueCode.InvalidID}@states[3].id`],
    ['invalid transition id', (d) => (d.transitions[0]!.id = ''), `error:${IssueCode.InvalidID}@transitions[0].id`],
    [
      'empty states',
      (d) => {
        d.states = [];
        d.transitions = [];
      },
      `error:${IssueCode.EmptyStates}@states`,
    ],
    ['duplicate state id', (d) => (d.states[3]!.id = 'approved'), `error:${IssueCode.DuplicateStateID}@states[3].id`],
    [
      'invalid state type',
      (d) => ((d.states[1] as { type: string }).type = 'MIDDLE'),
      `error:${IssueCode.InvalidStateType}@states[1].type`,
    ],
    ['initial state missing', (d) => (d.initial_state = 'nope'), `error:${IssueCode.InitialStateMissing}@initial_state`],
    [
      'initial state wrong type',
      (d) => (d.initial_state = 'pending_check'),
      `error:${IssueCode.InitialStateWrongType}@initial_state`,
    ],
    [
      'multiple initial states',
      (d) => (d.states[1]!.type = 'INITIAL'),
      `error:${IssueCode.MultipleInitialStates}@states`,
    ],
    [
      'no final state',
      (d) => {
        d.states[2]!.type = 'INTERMEDIATE';
        d.states[3]!.type = 'INTERMEDIATE';
      },
      `error:${IssueCode.NoFinalState}@states`,
    ],
    [
      'duplicate transition id',
      (d) => (d.transitions[1]!.id = 'tr_submit_review'),
      `error:${IssueCode.DuplicateTransitionID}@transitions[1].id`,
    ],
    ['unknown from', (d) => (d.transitions[0]!.from = 'ghost'), `error:${IssueCode.UnknownFromState}@transitions[0].from`],
    ['unknown to', (d) => (d.transitions[0]!.to = 'ghost'), `error:${IssueCode.UnknownToState}@transitions[0].to`],
    [
      'transition from final',
      (d) => d.transitions.push({ ...structuredClone(d.transitions[0]!), id: 'tr_x', from: 'approved', to: 'draft' }),
      `error:${IssueCode.TransitionFromFinal}@transitions[2].from`,
    ],
    [
      'empty allowed roles',
      (d) => (d.transitions[0]!.allowed_roles = []),
      `error:${IssueCode.EmptyAllowedRoles}@transitions[0].allowed_roles`,
    ],
    [
      'invalid strategy',
      (d) => ((d.transitions[1]!.approval_config as { strategy: string }).strategy = 'MAJORITY'),
      `error:${IssueCode.InvalidStrategy}@transitions[1].approval_config.strategy`,
    ],
    [
      'quorum without min approvals',
      (d) => delete d.transitions[1]!.approval_config.min_approvals,
      `error:${IssueCode.QuorumMinApprovals}@transitions[1].approval_config.min_approvals`,
    ],
    [
      'ALL without eligible count',
      (d) => {
        d.transitions[1]!.approval_config.strategy = 'ALL';
        delete d.transitions[1]!.approval_config.min_approvals;
      },
      `error:${IssueCode.AllEligibleCount}@transitions[1].approval_config.eligible_count`,
    ],
    [
      'unknown reject state',
      (d) => (d.transitions[1]!.approval_config.reject_state = 'ghost'),
      `error:${IssueCode.UnknownRejectState}@transitions[1].approval_config.reject_state`,
    ],
    [
      'invalid post action',
      (d) => (d.transitions[0]!.post_actions = [{ type: 'EMAIL' }]),
      `error:${IssueCode.InvalidPostAction}@transitions[0].post_actions[0].type`,
    ],
    [
      'unreachable state',
      (d) => delete d.transitions[1]!.approval_config.reject_state,
      `warning:${IssueCode.UnreachableState}@states[3].id`,
    ],
    ['empty transition name', (d) => (d.transitions[0]!.name = ' '), `warning:${IssueCode.EmptyTransitionName}@transitions[0].name`],
    [
      'approval fields ignored',
      (d) => (d.transitions[0]!.approval_config = { required: false, strategy: 'QUORUM', min_approvals: 2 }),
      `warning:${IssueCode.ApprovalFieldsIgnored}@transitions[0].approval_config`,
    ],
  ];

  it.each(cases)('%s', (_name, mutate, expected) => {
    const def = base();
    mutate(def);
    expect(codes(def)).toContain(expected);
  });

  it('accepts ALL with eligible_count and empty strategy (normalized to ANY_ONE server-side)', () => {
    const def = base();
    def.transitions[1]!.approval_config = { required: true, strategy: 'ALL', eligible_count: 3 };
    def.transitions[0]!.approval_config = { required: true };
    expect(checkDefinition(def).filter((i) => i.severity === 'error')).toEqual([]);
  });

  it('prevent_self_approval alone on a non-approval transition is not a warning', () => {
    const def = base();
    def.transitions[0]!.approval_config = { required: false, prevent_self_approval: true };
    expect(checkDefinition(def)).toEqual([]);
  });

  it('maps issue paths to graph elements', () => {
    const def = base();
    expect(issueTarget({ path: 'states[1].type' }, def)).toEqual({ kind: 'node', id: 'pending_check' });
    expect(issueTarget({ path: 'transitions[1].guard_expression' }, def)).toEqual({ kind: 'edge', id: 'tr_approve' });
    expect(issueTarget({ path: 'initial_state' }, def)).toEqual({ kind: 'node', id: 'draft' });
    expect(issueTarget({ path: 'workflow_id' }, def)).toBeUndefined();
    expect(issueTarget({ path: 'states[9].id' }, def)).toBeUndefined();
  });

  it('reports MULTIPLE_INITIAL_STATES once at "states"', () => {
    const def = base();
    def.states[1]!.type = 'INITIAL';
    def.states[2]!.type = 'INITIAL';
    expect(checkDefinition(def).filter((i) => i.code === IssueCode.MultipleInitialStates)).toEqual([
      expect.objectContaining({ path: 'states', severity: 'error' }),
    ]);
  });

  it('follows reject_state for reachability only when approval is required', () => {
    const def = base();
    // reject_state set but required=false: "rejected" becomes unreachable (plus the ignored-fields warning)
    def.transitions[1]!.approval_config = { required: false, reject_state: 'rejected' };
    expect(codes(def)).toContain(`warning:${IssueCode.UnreachableState}@states[3].id`);
    expect(codes(def)).toContain(`warning:${IssueCode.ApprovalFieldsIgnored}@transitions[1].approval_config`);
  });

  it('reports duplicates on the later occurrence and skips them for reachability', () => {
    const def = base();
    def.states.push({ id: 'draft', label: 'Copy', type: 'INTERMEDIATE' });
    expect(codes(def)).toContain(`error:${IssueCode.DuplicateStateID}@states[4].id`);
    expect(codes(def).filter((c) => c.includes(IssueCode.UnreachableState))).toEqual([]);
  });

  it('reports INITIAL_STATE_MISSING even when there are no states', () => {
    const def = base();
    def.states = [];
    def.transitions = [];
    expect(codes(def)).toEqual([
      `error:${IssueCode.EmptyStates}@states`,
      `error:${IssueCode.InitialStateMissing}@initial_state`,
    ]);
  });
});
