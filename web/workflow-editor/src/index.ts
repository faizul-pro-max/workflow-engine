// Library entry point for embedding the workflow editor in host applications.
export { WorkflowEditor, STARTER_DEFINITION } from './components/WorkflowEditor';
export type { WorkflowEditorProps } from './components/WorkflowEditor';
export { StateNode } from './components/StateNode';
export { TransitionEdge } from './components/TransitionEdge';

export {
  definitionToGraph,
  graphToDefinition,
  createTransitionEdge,
  renameState,
  autoLayoutNodes,
  parseDefinitionJson,
} from './serializer/serializer';
export type { DefinitionBase, StateFlowNode, TransitionFlowEdge, WorkflowGraph } from './serializer/serializer';
export { computeLayout } from './serializer/layout';
export { checkDefinition, issueTarget, IssueCode, ID_PATTERN } from './serializer/graphChecks';

export { createApiClient, ApiError, BackendUnavailableError } from './api/client';
export type { ApiClientOptions, WorkflowApiClient, DefinitionValidationResult } from './api/client';
export { useCelValidation } from './hooks/useCelValidation';
export type { CelValidator, CelStatus, CelValidationState } from './hooks/useCelValidation';
export { celHeuristic } from './hooks/celHeuristic';

export type * from './types/workflow';
