import { afterEach, describe, expect, it, vi } from 'vitest';

const { fetchWorkflowStatusMock } = vi.hoisted(() => ({
	fetchWorkflowStatusMock: vi.fn()
}));

vi.mock('$lib/api/simplefin', () => ({
	fetchWorkflowStatus: (...args: unknown[]) => fetchWorkflowStatusMock(...args)
}));

import { pollPrivacyWorkflow } from './privacy';

describe('pollPrivacyWorkflow', () => {
	afterEach(() => {
		vi.useRealTimers();
		vi.clearAllMocks();
	});

	it('resolves as soon as the workflow completes', async () => {
		fetchWorkflowStatusMock.mockResolvedValue({
			workflow_id: 'wf-1',
			status: 'COMPLETED'
		});

		await expect(pollPrivacyWorkflow('wf-1')).resolves.toBeUndefined();
		expect(fetchWorkflowStatusMock).toHaveBeenCalledTimes(1);
		expect(fetchWorkflowStatusMock).toHaveBeenCalledWith('wf-1');
	});

	it('throws with the workflow last_error on FAILED', async () => {
		fetchWorkflowStatusMock.mockResolvedValue({
			workflow_id: 'wf-2',
			status: 'FAILED',
			last_error: 'Privacy.com rejected the connection'
		});

		await expect(pollPrivacyWorkflow('wf-2')).rejects.toThrow(
			'Privacy.com rejected the connection'
		);
	});

	it('falls back to a generic message when FAILED carries no last_error', async () => {
		fetchWorkflowStatusMock.mockResolvedValue({ workflow_id: 'wf-3', status: 'FAILED' });

		await expect(pollPrivacyWorkflow('wf-3')).rejects.toThrow(
			'Privacy.com sync workflow failed'
		);
	});

	it('keeps polling while the workflow is still running', async () => {
		vi.useFakeTimers();
		fetchWorkflowStatusMock
			.mockResolvedValueOnce({ workflow_id: 'wf-4', status: 'RUNNING' })
			.mockResolvedValueOnce({ workflow_id: 'wf-4', status: 'RETRYING' })
			.mockResolvedValue({ workflow_id: 'wf-4', status: 'COMPLETED' });

		const pending = pollPrivacyWorkflow('wf-4');
		await vi.advanceTimersByTimeAsync(5_000);
		await expect(pending).resolves.toBeUndefined();
		expect(fetchWorkflowStatusMock).toHaveBeenCalledTimes(3);
	});

	it('gives up after 20 polls without a terminal state', async () => {
		vi.useFakeTimers();
		fetchWorkflowStatusMock.mockResolvedValue({ workflow_id: 'wf-5', status: 'RUNNING' });

		const pending = pollPrivacyWorkflow('wf-5');
		await vi.advanceTimersByTimeAsync(60_000);
		await expect(pending).resolves.toBeUndefined();
		expect(fetchWorkflowStatusMock).toHaveBeenCalledTimes(20);
	});
});