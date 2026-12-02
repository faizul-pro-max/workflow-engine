import { act, fireEvent, render, screen, within } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import customs from '../fixtures/customs_clearance.json';
import type { WorkflowDefinition } from '../types/workflow';
import { WorkflowEditor } from './WorkflowEditor';

const fixture = customs as WorkflowDefinition;

afterEach(() => {
  vi.unstubAllGlobals();
});

describe('<WorkflowEditor />', () => {
  it('renders one node per state and the workflow panel', () => {
    const { container } = render(<WorkflowEditor definition={fixture} celValidator={async () => ({ valid: true, issues: [] })} />);
    expect(container.querySelectorAll('.react-flow__node')).toHaveLength(4);
    for (const id of ['draft', 'pending_check', 'approved', 'rejected']) {
      expect(screen.getByTestId(`state-node-${id}`)).toBeInTheDocument();
    }
    expect(screen.getByTestId('state-node-approved')).toHaveTextContent('Cleared for Submission');
    expect(screen.getByTestId('state-node-approved')).toHaveTextContent('Final');
    expect(screen.getByTestId('workflow-panel')).toHaveTextContent('Customs Clearance');
    expect(screen.getByTestId('issues-panel')).toHaveTextContent('No issues found.');
  });

  it('clicking a transition opens the TransitionDrawer with its fields filled in', async () => {
    const celValidator = vi.fn().mockResolvedValue({ valid: true, issues: [] });
    render(<WorkflowEditor definition={fixture} celValidator={celValidator} />);

    const label = await screen.findByTestId('edge-label-tr_approve');
    expect(label).toHaveTextContent('Approve & Sign Off');
    expect(label).toHaveTextContent('approval: QUORUM 2');
    fireEvent.click(label);

    const drawer = await screen.findByTestId('transition-drawer');
    const d = within(drawer);
    expect(d.getByLabelText('ID')).toHaveValue('tr_approve');
    expect(d.getByLabelText('Name')).toHaveValue('Approve & Sign Off');
    expect(d.getByLabelText('From')).toHaveValue('pending_check');
    expect(d.getByLabelText('To')).toHaveValue('approved');
    expect(d.getByText('compliance_checker')).toBeInTheDocument();
    expect(d.getByText('compliance_lead')).toBeInTheDocument();
    expect(d.getByLabelText('Guard expression (CEL)')).toHaveValue('invoice.amount <= 100000 || doc.hs_verified == true');
    expect(d.getByLabelText(/Requires approval/)).toBeChecked();
    expect(d.getByLabelText('Strategy')).toHaveValue('QUORUM');
    expect(d.getByLabelText('Minimum approvals')).toHaveValue(2);
    expect(d.getByLabelText(/Prevent self-approval/)).toBeChecked();
    expect(d.getByLabelText('On reject, move to')).toHaveValue('rejected');
    expect(d.getAllByLabelText('Post action target')[0]).toHaveValue('workflow.transition.completed');
  });

  it('edits flow through onChange as a canonical definition with issues', async () => {
    const onChange = vi.fn();
    render(
      <WorkflowEditor definition={fixture} onChange={onChange} celValidator={async () => ({ valid: true, issues: [] })} />,
    );
    fireEvent.click(await screen.findByTestId('edge-label-tr_submit_review'));
    const drawer = await screen.findByTestId('transition-drawer');
    fireEvent.click(within(drawer).getByRole('button', { name: 'Remove role agent_maker' }));

    expect(onChange).toHaveBeenCalled();
    const [def, issues] = onChange.mock.calls.at(-1) as [WorkflowDefinition, { code: string }[]];
    expect(def.transitions[0]?.allowed_roles).toEqual([]);
    expect(def.states[0]?.meta?.position).toEqual({ x: 0, y: 0 });
    expect(issues.map((i) => i.code)).toContain('EMPTY_ALLOWED_ROLES');
    expect(screen.getByTestId('issues-panel')).toHaveTextContent('EMPTY_ALLOWED_ROLES');
  });

  it('keeps editing when the backend is unreachable and says validation is unavailable', async () => {
    vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new TypeError('Failed to fetch')));
    render(<WorkflowEditor definition={fixture} apiBaseUrl="http://127.0.0.1:1" />);

    fireEvent.click(screen.getByRole('button', { name: 'Validate' }));
    expect(await screen.findByTestId('editor-status')).toHaveTextContent(/Validation unavailable/);
    expect(screen.getByTestId('issues-panel')).toHaveTextContent(/Server validation unavailable/);

    fireEvent.click(await screen.findByTestId('edge-label-tr_approve'));
    const status = await screen.findByTestId('cel-status');
    await act(async () => {
      await new Promise((r) => setTimeout(r, 450));
    });
    expect(status).toHaveTextContent('Server validation unavailable');
    // the drawer is still editable
    const name = within(screen.getByTestId('transition-drawer')).getByLabelText('Name');
    fireEvent.change(name, { target: { value: 'Sign off' } });
    expect(await screen.findByTestId('edge-label-tr_approve')).toHaveTextContent('Sign off');
  });

  it('renames a state from the StateDrawer and keeps transitions connected', async () => {
    const onChange = vi.fn();
    render(<WorkflowEditor definition={fixture} onChange={onChange} celValidator={async () => ({ valid: true, issues: [] })} />);
    fireEvent.click(screen.getByTestId('state-node-pending_check'));
    const drawer = await screen.findByTestId('state-drawer');
    const id = within(drawer).getByLabelText('ID');
    fireEvent.change(id, { target: { value: 'review' } });
    fireEvent.blur(id);
    const [def] = onChange.mock.calls.at(-1) as [WorkflowDefinition];
    expect(def.states[1]?.id).toBe('review');
    expect(def.transitions.map((t) => [t.from, t.to])).toEqual([
      ['draft', 'review'],
      ['review', 'approved'],
    ]);
  });

  it('publishes through onPublish after validation (server unavailable does not block)', async () => {
    vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new TypeError('Failed to fetch')));
    const onPublish = vi.fn().mockResolvedValue(undefined);
    render(<WorkflowEditor definition={fixture} onPublish={onPublish} />);
    fireEvent.click(screen.getByRole('button', { name: 'Publish' }));
    expect(await screen.findByText('Published (server validation unavailable)')).toBeInTheDocument();
    expect(onPublish).toHaveBeenCalledTimes(1);
    expect((onPublish.mock.calls[0]?.[0] as WorkflowDefinition).workflow_id).toBe('wf_customs_clearance');
  });

  it('reloads when the host passes a different definition, but not when it echoes onChange', async () => {
    let emitted: WorkflowDefinition | undefined;
    const cel = async () => ({ valid: true, issues: [] });
    const { container, rerender } = render(
      <WorkflowEditor definition={fixture} celValidator={cel} onChange={(d) => (emitted = d)} />,
    );
    fireEvent.click(await screen.findByTestId('edge-label-tr_submit_review'));
    fireEvent.change(within(screen.getByTestId('transition-drawer')).getByLabelText('Name'), {
      target: { value: 'Submit' },
    });
    expect(emitted?.transitions[0]?.name).toBe('Submit');

    // echo: the drawer stays open, nothing reloads
    rerender(<WorkflowEditor definition={emitted} celValidator={cel} onChange={(d) => (emitted = d)} />);
    expect(screen.getByTestId('transition-drawer')).toBeInTheDocument();

    // a fresh copy of the original fixture replaces the edited graph
    rerender(<WorkflowEditor definition={structuredClone(fixture)} celValidator={cel} />);
    expect(await screen.findByTestId('edge-label-tr_submit_review')).toHaveTextContent('Submit for Verification');
    expect(screen.queryByTestId('transition-drawer')).not.toBeInTheDocument();

    const small: WorkflowDefinition = {
      workflow_id: 'wf_small',
      version: 1,
      initial_state: 'a',
      states: [
        { id: 'a', label: 'A', type: 'INITIAL' },
        { id: 'b', label: 'B', type: 'FINAL' },
      ],
      transitions: [],
    };
    rerender(<WorkflowEditor definition={small} celValidator={cel} />);
    expect(container.querySelectorAll('.react-flow__node')).toHaveLength(2);
  });
});
