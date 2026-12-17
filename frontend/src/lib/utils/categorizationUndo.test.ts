import { describe, expect, it } from 'vitest';
import {
	buildUndoLabel,
	buildUndoPatch,
	hasCategoryAssignmentChanged,
	isUndoShortcutEvent,
	type TransactionCategorySnapshot
} from './categorizationUndo';

function makeSnapshot(
	overrides: Partial<TransactionCategorySnapshot> = {}
): TransactionCategorySnapshot {
	return {
		txId: 'tx-1',
		isQueued: false,
		prevCategoryId: null,
		prevPlannedIncomeId: null,
		prevBudgetMonth: null,
		budgetMonthChanged: false,
		merchantLabel: 'Starbucks',
		...overrides
	};
}

describe('buildUndoPatch', () => {
	it('restores a previous category when one existed', () => {
		const patch = buildUndoPatch(makeSnapshot({ prevCategoryId: 'cat-groceries' }));
		expect(patch.categoryId).toBe('cat-groceries');
		expect(patch.clearCategory).toBeUndefined();
	});

	it('clears the category when the transaction was uncategorized', () => {
		const patch = buildUndoPatch(makeSnapshot({ prevCategoryId: null }));
		expect(patch.categoryId).toBeUndefined();
		expect(patch.clearCategory).toBe(true);
	});

	it('restores a previous planned income and clears the category alongside it', () => {
		const patch = buildUndoPatch(
			makeSnapshot({ prevPlannedIncomeId: 'inc-paycheck', prevCategoryId: 'cat-x' })
		);
		expect(patch.plannedIncomeId).toBe('inc-paycheck');
		expect(patch.clearCategory).toBe(true);
	});

	it('clears the income assignment when there was none', () => {
		const patch = buildUndoPatch(makeSnapshot({ prevPlannedIncomeId: null }));
		expect(patch.plannedIncomeId).toBeUndefined();
		expect(patch.clearPlannedIncome).toBe(true);
	});

	it('restores a previous budget month when the action moved months', () => {
		const patch = buildUndoPatch(
			makeSnapshot({ budgetMonthChanged: true, prevBudgetMonth: '2026-11' })
		);
		expect(patch.budgetMonth).toBe('2026-11');
		expect(patch.clearBudgetMonth).toBeUndefined();
	});

	it('clears the budget month when the transaction had no override', () => {
		const patch = buildUndoPatch(makeSnapshot({ budgetMonthChanged: true }));
		expect(patch.budgetMonth).toBeUndefined();
		expect(patch.clearBudgetMonth).toBe(true);
	});

	it('leaves the budget month untouched when it did not change', () => {
		const patch = buildUndoPatch(
			makeSnapshot({ prevCategoryId: 'cat-1', prevBudgetMonth: '2026-11' })
		);
		expect(patch.budgetMonth).toBeUndefined();
		expect(patch.clearBudgetMonth).toBeUndefined();
	});
});

describe('buildUndoLabel', () => {
	it('describes a single categorization with a target', () => {
		expect(
			buildUndoLabel({
				verb: 'categorize',
				count: 1,
				merchantLabel: 'Starbucks',
				targetLabel: 'Coffee'
			})
		).toBe('Categorized "Starbucks" → Coffee');
	});

	it('describes a single income assignment', () => {
		expect(
			buildUndoLabel({
				verb: 'assign',
				count: 1,
				merchantLabel: 'Payroll',
				targetLabel: 'Paycheck'
			})
		).toBe('Assigned "Payroll" → Paycheck');
	});

	it('describes clearing a category and clearing an income assignment', () => {
		expect(
			buildUndoLabel({ verb: 'categorize', count: 1, merchantLabel: 'Starbucks' })
		).toBe('Cleared category on "Starbucks"');
		expect(
			buildUndoLabel({ verb: 'assign', count: 1, merchantLabel: 'Payroll' })
		).toBe('Cleared income assignment on "Payroll"');
	});

	it('describes bulk actions with a count and no merchant name', () => {
		expect(
			buildUndoLabel({
				verb: 'categorize',
				count: 4,
				targetLabel: 'Groceries'
			})
		).toBe('Categorized 4 transactions → Groceries');
		expect(buildUndoLabel({ verb: 'categorize', count: 4 })).toBe(
			'Cleared categorization on 4 transactions'
		);
	});

	it('falls back to a generic noun when the merchant is unknown', () => {
		expect(
			buildUndoLabel({ verb: 'categorize', count: 1, merchantLabel: null, targetLabel: 'Coffee' })
		).toBe('Categorized the transaction → Coffee');
	});
});

describe('hasCategoryAssignmentChanged', () => {
	it('is false for edits that only touch notes or merchant', () => {
		expect(
			hasCategoryAssignmentChanged(
				{ categoryId: 'cat-1', plannedIncomeId: null },
				{ userNotes: 'looked up', merchantClean: 'Starbucks Corp' }
			)
		).toBe(false);
	});

	it('detects a category change and an explicit re-assignment of the same category', () => {
		expect(
			hasCategoryAssignmentChanged({ categoryId: 'cat-1', plannedIncomeId: null }, { categoryId: 'cat-2' })
		).toBe(true);
		expect(
			hasCategoryAssignmentChanged({ categoryId: 'cat-1', plannedIncomeId: null }, { categoryId: 'cat-1' })
		).toBe(false);
	});

	it('detects clearing a category only when one was set', () => {
		expect(hasCategoryAssignmentChanged({ categoryId: 'cat-1', plannedIncomeId: null }, { clearCategory: true })).toBe(true);
		expect(hasCategoryAssignmentChanged({ categoryId: null, plannedIncomeId: null }, { clearCategory: true })).toBe(false);
	});

	it('detects planned income changes', () => {
		expect(
			hasCategoryAssignmentChanged(
				{ categoryId: null, plannedIncomeId: null },
				{ plannedIncomeId: 'inc-1' }
			)
		).toBe(true);
		expect(
			hasCategoryAssignmentChanged(
				{ categoryId: null, plannedIncomeId: 'inc-1' },
				{ clearPlannedIncome: true }
			)
		).toBe(true);
		expect(
			hasCategoryAssignmentChanged(
				{ categoryId: null, plannedIncomeId: 'inc-1' },
				{ plannedIncomeId: 'inc-1' }
			)
		).toBe(false);
	});
});

describe('isUndoShortcutEvent', () => {
	function makeEvent(init: Partial<KeyboardEvent> & { key?: string }): KeyboardEvent {
		const event = new KeyboardEvent('keydown', {
			key: 'z',
			...init
		});
		return event;
	}

	it('matches Ctrl+Z and Cmd+Z without modifiers', () => {
		expect(isUndoShortcutEvent(makeEvent({ ctrlKey: true }))).toBe(true);
		expect(isUndoShortcutEvent(makeEvent({ metaKey: true }))).toBe(true);
	});

	it('ignores other chords and keys', () => {
		expect(isUndoShortcutEvent(makeEvent({}))).toBe(false);
		expect(isUndoShortcutEvent(makeEvent({ ctrlKey: true, shiftKey: true }))).toBe(false);
		expect(isUndoShortcutEvent(makeEvent({ ctrlKey: true, altKey: true }))).toBe(false);
		expect(isUndoShortcutEvent(makeEvent({ ctrlKey: true, key: 'a' }))).toBe(false);
	});

	it('ignores the shortcut while typing in editable targets', () => {
		const input = document.createElement('input');
		document.body.append(input);
		const event = makeEvent({ ctrlKey: true });
		input.dispatchEvent(event);
		expect(event.target).toBe(input);
		expect(isUndoShortcutEvent(event)).toBe(false);
		input.remove();

		const editable = document.createElement('div');
		// Set the attribute directly: jsdom does not implement the contentEditable IDL.
		editable.setAttribute('contenteditable', 'true');
		document.body.append(editable);
		const event2 = makeEvent({ ctrlKey: true });
		editable.dispatchEvent(event2);
		expect(isUndoShortcutEvent(event2)).toBe(false);
		editable.remove();
	});
});