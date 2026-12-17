import { fireEvent, render } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import CategorizationUndoToast from './CategorizationUndoToast.svelte';

const baseProps = () => ({
	entryId: 'entry-1',
	label: 'Categorized "Starbucks" → Coffee',
	onUndo: vi.fn(),
	onDismiss: vi.fn()
});

describe('CategorizationUndoToast', () => {
	beforeEach(() => {
		vi.useFakeTimers();
	});

	afterEach(() => {
		vi.useRealTimers();
		vi.restoreAllMocks();
	});

	it('renders the label with an Undo button and a dismiss button', () => {
		const { getByTestId } = render(CategorizationUndoToast, { props: baseProps() });
		const toast = getByTestId('categorization-undo-toast');
		expect(toast.getAttribute('role')).toBe('status');
		expect(getByTestId('categorization-undo-label').textContent).toContain(
			'Categorized "Starbucks" → Coffee'
		);
		expect(getByTestId('categorization-undo-btn').textContent).toContain('Undo');
		expect(getByTestId('categorization-undo-dismiss-btn')).toBeTruthy();
	});

	it('auto-dismisses after 6 seconds', async () => {
		const props = baseProps();
		const { getByTestId } = render(CategorizationUndoToast, { props });
		await vi.advanceTimersByTimeAsync(5750);
		expect(getByTestId('categorization-undo-toast')).toBeTruthy();
		expect(props.onDismiss).not.toHaveBeenCalled();
		await vi.advanceTimersByTimeAsync(500);
		expect(props.onDismiss).toHaveBeenCalledTimes(1);
	});

	it('pauses the countdown while hovered and resumes after leaving', async () => {
		const props = baseProps();
		const { getByTestId } = render(CategorizationUndoToast, { props });
		const toast = getByTestId('categorization-undo-toast');

		fireEvent(toast, new Event('pointerenter'));
		await vi.advanceTimersByTimeAsync(10000);
		expect(props.onDismiss).not.toHaveBeenCalled();

		fireEvent(toast, new Event('pointerleave'));
		await vi.advanceTimersByTimeAsync(6250);
		expect(props.onDismiss).toHaveBeenCalledTimes(1);
	});

	it('pauses the countdown while focused', async () => {
		const props = baseProps();
		const { getByTestId } = render(CategorizationUndoToast, { props });
		const toast = getByTestId('categorization-undo-toast');

		await fireEvent.focusIn(toast);
		await vi.advanceTimersByTimeAsync(10000);
		expect(props.onDismiss).not.toHaveBeenCalled();

		await fireEvent.focusOut(toast);
		await vi.advanceTimersByTimeAsync(6250);
		expect(props.onDismiss).toHaveBeenCalledTimes(1);
	});

	it('calls onUndo from the Undo button', async () => {
		const props = baseProps();
		const { getByTestId } = render(CategorizationUndoToast, { props });
		await fireEvent.click(getByTestId('categorization-undo-btn'));
		expect(props.onUndo).toHaveBeenCalledTimes(1);
	});

	it('shows an in-flight state and ignores further Undo clicks', async () => {
		const props = { ...baseProps(), undoing: true };
		const { getByTestId } = render(CategorizationUndoToast, { props });
		const btn = getByTestId('categorization-undo-btn');
		expect(btn.textContent).toContain('Undoing');
		expect((btn as HTMLButtonElement).disabled).toBe(true);
		await fireEvent.click(btn);
		expect(props.onUndo).not.toHaveBeenCalled();
	});

	it('dismisses from the ✕ button', async () => {
		const props = baseProps();
		const { getByTestId } = render(CategorizationUndoToast, { props });
		await fireEvent.click(getByTestId('categorization-undo-dismiss-btn'));
		expect(props.onDismiss).toHaveBeenCalledTimes(1);
		expect(props.onUndo).not.toHaveBeenCalled();
	});

	it('triggers Undo on Ctrl+Z and Cmd+Z outside editable targets', async () => {
		const props = baseProps();
		render(CategorizationUndoToast, { props });

		await fireEvent.keyDown(window, { key: 'z', ctrlKey: true });
		await fireEvent.keyDown(window, { key: 'Z', metaKey: true });
		expect(props.onUndo).toHaveBeenCalledTimes(2);

		// Plain z, shifted chords, and unmodified z are left alone.
		await fireEvent.keyDown(window, { key: 'z' });
		await fireEvent.keyDown(window, { key: 'z', ctrlKey: true, shiftKey: true });
		expect(props.onUndo).toHaveBeenCalledTimes(2);
	});

	it('ignores the shortcut while typing in an input', async () => {
		const props = baseProps();
		const { container } = render(CategorizationUndoToast, { props });
		const input = document.createElement('input');
		container.append(input);

		await fireEvent.keyDown(input, { key: 'z', ctrlKey: true });
		expect(props.onUndo).not.toHaveBeenCalled();
	});

	it('shows an error inline and keeps the toast open for retry', async () => {
		const props = { ...baseProps(), error: 'Could not undo. Please try again.' };
		const { getByTestId } = render(CategorizationUndoToast, { props });
		expect(getByTestId('categorization-undo-error').textContent).toContain(
			'Could not undo. Please try again.'
		);

		await vi.advanceTimersByTimeAsync(20000);
		expect(props.onDismiss).not.toHaveBeenCalled();
		expect(getByTestId('categorization-undo-toast')).toBeTruthy();
	});
});