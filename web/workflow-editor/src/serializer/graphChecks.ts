import type { DefinitionIssue, Severity, WorkflowDefinition } from '../types/workflow';

/**
 * Client-side structural checks mirroring internal/definition/validator.go
 * (same issue codes and path syntax). CEL compilation is NOT checked here: the
 * backend endpoint POST /v1/cel/validate is the authority for guard expressions.
 */
export const IssueCode = {
  EmptyWorkflowID: 'EMPTY_WORKFLOW_ID',
  InvalidID: 'INVALID_ID',
  EmptyStates: 'EMPTY_STATES',
  DuplicateStateID: 'DUPLICATE_STATE_ID',
  InvalidStateType: 'INVALID_STATE_TYPE',
  InitialStateMissing: 'INITIAL_STATE_MISSING',
  InitialStateWrongType: 'INITIAL_STATE_WRONG_TYPE',
  MultipleInitialStates: 'MULTIPLE_INITIAL_STATES',
  NoFinalState: 'NO_FINAL_STATE',
  DuplicateTransitionID: 'DUPLICATE_TRANSITION_ID',
  UnknownFromState: 'UNKNOWN_FROM_STATE',
  UnknownToState: 'UNKNOWN_TO_STATE',
  TransitionFromFinal: 'TRANSITION_FROM_FINAL',
  EmptyAllowedRoles: 'EMPTY_ALLOWED_ROLES',
  InvalidStrategy: 'INVALID_STRATEGY',
  QuorumMinApprovals: 'QUORUM_MIN_APPROVALS',
  AllEligibleCount: 'ALL_ELIGIBLE_COUNT',
  UnknownRejectState: 'UNKNOWN_REJECT_STATE',
  CELCompileError: 'CEL_COMPILE_ERROR',
  InvalidPostAction: 'INVALID_POST_ACTION',
  UnreachableState: 'UNREACHABLE_STATE',
  EmptyTransitionName: 'EMPTY_TRANSITION_NAME',
  ApprovalFieldsIgnored: 'APPROVAL_FIELDS_IGNORED',
} as const;

export const ID_PATTERN = /^[A-Za-z0-9_.-]{1,128}$/;
export const STATE_TYPES = ['INITIAL', 'INTERMEDIATE', 'FINAL'] as const;
export const STRATEGIES = ['ANY_ONE', 'ALL', 'QUORUM'] as const;
export const POST_ACTION_TYPES = ['WEBHOOK', 'EVENT'] as const;

export function isValidId(id: string): boolean {
  return ID_PATTERN.test(id);
}

export function checkDefinition(def: WorkflowDefinition): DefinitionIssue[] {
  const issues: DefinitionIssue[] = [];
  const add = (path: string, code: string, message: string, severity: Severity = 'error') =>
    issues.push({ path, code, message, severity });

  // Workflow id
  if (!def.workflow_id || def.workflow_id.trim() === '') {
    add('workflow_id', IssueCode.EmptyWorkflowID, 'workflow_id must not be empty');
  } else if (!isValidId(def.workflow_id)) {
    add('workflow_id', IssueCode.InvalidID, `workflow_id "${def.workflow_id}" must match ${ID_PATTERN.source}`);
  }

  // States
  const states = def.states ?? [];
  const transitions = def.transitions ?? [];
  const stateTypes = new Map<string, string>();
  if (states.length === 0) {
    add('states', IssueCode.EmptyStates, 'workflow must define at least one state');
  }
  const initialIdx: number[] = [];
  let finalCount = 0;
  states.forEach((s, i) => {
    if (!isValidId(s.id ?? '')) {
      add(`states[${i}].id`, IssueCode.InvalidID, `state id "${s.id ?? ''}" must match ${ID_PATTERN.source}`);
    }
    if (stateTypes.has(s.id)) {
      add(`states[${i}].id`, IssueCode.DuplicateStateID, `duplicate state id "${s.id}"`);
    } else {
      stateTypes.set(s.id, s.type);
    }
    if (!(STATE_TYPES as readonly string[]).includes(s.type)) {
      add(`states[${i}].type`, IssueCode.InvalidStateType, `state "${s.id}" has invalid type "${String(s.type)}"`);
    }
    if (s.type === 'INITIAL') initialIdx.push(i);
    if (s.type === 'FINAL') finalCount++;
  });

  if (initialIdx.length > 1) {
    add(
      'states',
      IssueCode.MultipleInitialStates,
      `exactly one INITIAL state is allowed, found ${initialIdx.length} (${initialIdx.map((i) => states[i]?.id).join(', ')})`,
    );
  }
  if (!def.initial_state || !stateTypes.has(def.initial_state)) {
    add(
      'initial_state',
      IssueCode.InitialStateMissing,
      def.initial_state
        ? `initial_state "${def.initial_state}" does not reference a known state`
        : 'initial_state must be set',
    );
  } else if (stateTypes.get(def.initial_state) !== 'INITIAL') {
    add(
      'initial_state',
      IssueCode.InitialStateWrongType,
      `initial_state "${def.initial_state}" must have type INITIAL`,
    );
  }
  if (states.length > 0 && finalCount === 0) {
    add('states', IssueCode.NoFinalState, 'workflow must have at least one FINAL state');
  }

  // Transitions
  const seenTr = new Set<string>();
  transitions.forEach((t, i) => {
    const p = `transitions[${i}]`;
    if (!isValidId(t.id ?? '')) {
      add(`${p}.id`, IssueCode.InvalidID, `transition id "${t.id ?? ''}" must match ${ID_PATTERN.source}`);
    }
    if (seenTr.has(t.id)) {
      add(`${p}.id`, IssueCode.DuplicateTransitionID, `duplicate transition id "${t.id}"`);
    } else {
      seenTr.add(t.id);
    }
    if (!stateTypes.has(t.from)) {
      add(`${p}.from`, IssueCode.UnknownFromState, `transition "${t.id}" references unknown from state "${t.from}"`);
    } else if (stateTypes.get(t.from) === 'FINAL') {
      add(`${p}.from`, IssueCode.TransitionFromFinal, `transition "${t.id}" leaves FINAL state "${t.from}"`);
    }
    if (!stateTypes.has(t.to)) {
      add(`${p}.to`, IssueCode.UnknownToState, `transition "${t.id}" references unknown to state "${t.to}"`);
    }
    if (!t.allowed_roles || t.allowed_roles.length === 0) {
      add(`${p}.allowed_roles`, IssueCode.EmptyAllowedRoles, `transition "${t.id}" must allow at least one role`);
    }
    if (!t.name || t.name.trim() === '') {
      add(`${p}.name`, IssueCode.EmptyTransitionName, `transition "${t.id}" has no name`, 'warning');
    }

    const ac = t.approval_config ?? { required: false };
    const ap = `${p}.approval_config`;
    if (ac.required) {
      const strategy = ac.strategy ?? '';
      if (strategy !== '' && !(STRATEGIES as readonly string[]).includes(strategy)) {
        add(`${ap}.strategy`, IssueCode.InvalidStrategy, `invalid approval strategy "${strategy}"`);
      }
      if (strategy === 'QUORUM' && !((ac.min_approvals ?? 0) >= 1)) {
        add(`${ap}.min_approvals`, IssueCode.QuorumMinApprovals, 'QUORUM strategy requires min_approvals >= 1');
      }
      if (strategy === 'ALL' && !((ac.eligible_count ?? 0) >= 1)) {
        add(`${ap}.eligible_count`, IssueCode.AllEligibleCount, 'ALL strategy requires eligible_count >= 1');
      }
      if (ac.reject_state && !stateTypes.has(ac.reject_state)) {
        add(`${ap}.reject_state`, IssueCode.UnknownRejectState, `reject_state "${ac.reject_state}" is not a known state`);
      }
    } else if (ac.strategy || ac.min_approvals || ac.eligible_count || ac.reject_state) {
      add(
        ap,
        IssueCode.ApprovalFieldsIgnored,
        'approval fields (strategy, min_approvals, eligible_count, reject_state) are ignored while required=false',
        'warning',
      );
    }

    (t.post_actions ?? []).forEach((pa, j) => {
      if (!(POST_ACTION_TYPES as readonly string[]).includes(pa.type)) {
        add(
          `${p}.post_actions[${j}].type`,
          IssueCode.InvalidPostAction,
          `post action type "${pa.type}" must be one of ${POST_ACTION_TYPES.join(', ')}`,
        );
      }
    });
  });

  // Reachability (warning): BFS from initial_state over `to` and reject_state edges.
  if (def.initial_state && stateTypes.has(def.initial_state)) {
    const reached = new Set<string>([def.initial_state]);
    const queue = [def.initial_state];
    while (queue.length > 0) {
      const cur = queue.shift() as string;
      for (const t of transitions) {
        if (t.from !== cur) continue;
        // reject_state edges only count for approval transitions (as in validator.go)
        const reject = t.approval_config?.required ? t.approval_config.reject_state : undefined;
        for (const next of [t.to, reject]) {
          if (next && stateTypes.has(next) && !reached.has(next)) {
            reached.add(next);
            queue.push(next);
          }
        }
      }
    }
    const firstIndex = new Map<string, number>();
    states.forEach((s, i) => {
      if (!firstIndex.has(s.id)) firstIndex.set(s.id, i);
    });
    states.forEach((s, i) => {
      if (firstIndex.get(s.id) !== i) return; // duplicates are reported elsewhere
      if (!reached.has(s.id)) {
        add(`states[${i}].id`, IssueCode.UnreachableState, `state "${s.id}" is unreachable from "${def.initial_state}"`, 'warning');
      }
    });
  }

  return issues;
}

export interface IssueTarget {
  kind: 'node' | 'edge';
  id: string;
}

/** Maps an issue path (e.g. "transitions[1].guard_expression") to the graph element it concerns. */
export function issueTarget(issue: Pick<DefinitionIssue, 'path'>, def: WorkflowDefinition): IssueTarget | undefined {
  const st = /^states\[(\d+)\]/.exec(issue.path);
  if (st) {
    const s = def.states?.[Number(st[1])];
    return s ? { kind: 'node', id: s.id } : undefined;
  }
  const tr = /^transitions\[(\d+)\]/.exec(issue.path);
  if (tr) {
    const t = def.transitions?.[Number(tr[1])];
    return t ? { kind: 'edge', id: t.id } : undefined;
  }
  if (issue.path === 'initial_state' && def.states?.some((s) => s.id === def.initial_state)) {
    return { kind: 'node', id: def.initial_state };
  }
  return undefined;
}
