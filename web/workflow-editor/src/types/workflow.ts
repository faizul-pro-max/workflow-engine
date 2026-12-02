export type StateType = 'INITIAL' | 'INTERMEDIATE' | 'FINAL';
export type ApprovalStrategy = 'ANY_ONE' | 'ALL' | 'QUORUM';
export type VoteDecision = 'APPROVE' | 'REJECT';

export interface StateSpec {
  id: string; label: string; type: StateType; category?: string;
  meta?: { position?: { x: number; y: number }; [k: string]: unknown };
}
export interface ApprovalConfig {
  required: boolean; strategy?: ApprovalStrategy; min_approvals?: number;
  prevent_self_approval?: boolean; eligible_count?: number; reject_state?: string;
}
export interface PostActionSpec { type: 'WEBHOOK' | 'EVENT' | string; target?: string; config?: Record<string, unknown>; }
export interface TransitionSpec {
  id: string; name: string; from: string; to: string; allowed_roles: string[];
  guard_expression?: string; approval_config: ApprovalConfig; post_actions?: PostActionSpec[];
}
export interface WorkflowDefinition {
  workflow_id: string; tenant_id?: string; version: number; name?: string; initial_state: string;
  states: StateSpec[]; transitions: TransitionSpec[]; created_at?: string;
}
export type Severity = 'error' | 'warning';
export interface DefinitionIssue { path: string; code: string; message: string; severity: Severity; }
export interface CelIssue { message: string; line?: number; column?: number; }
export interface CelValidationResult { valid: boolean; issues: CelIssue[]; }
export interface ApiErrorBody { error: { code: string; message: string; details?: unknown[] } }

// React Flow data payloads
export interface StateNodeData extends Record<string, unknown> { label: string; type: StateType; category?: string; meta?: StateSpec['meta']; }
export type TransitionEdgeData = Omit<TransitionSpec, 'id' | 'from' | 'to'> & Record<string, unknown>;
