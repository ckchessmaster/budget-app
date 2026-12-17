import type { TransactionItemModel, UpdateTransactionPayload } from '$lib/types/transaction';

/**
 * Pre-mutation snapshot of everything a categorization action can change on a
 * transaction, so the undo toast can restore it with a single PATCH.
 */
export interface TransactionCategorySnapshot {
	txId: string;
	/** True for offline-queued transactions (reverted in IndexedDB, not via the API). */
	isQueued: boolean;
	prevCategoryId: string | null;
	prevPlannedIncomeId: string | null;
	prevBudgetMonth: string | null;
	/** True when the action moved the transaction between months (cross-month drag-and-drop). */
	budgetMonthChanged: boolean;
	/** Display name (merchantClean or merchantRaw) used in the toast label. */
	merchantLabel: string;
}

export interface CategorizationUndoEntry {
	id: string;
	label: string;
	snapshots: TransactionCategorySnapshot[];
}

/** Builds the PATCH payload that restores a snapshot's prior categorization. */
export function buildUndoPatch(snapshot: TransactionCategorySnapshot): UpdateTransactionPayload {
	const patch: UpdateTransactionPayload = {};
	if (snapshot.prevPlannedIncomeId) {
		// Mirrors handleAssignTransactionToIncome: an income assignment clears the category.
		patch.plannedIncomeId = snapshot.prevPlannedIncomeId;
		patch.clearCategory = true;
	} else {
		if (snapshot.prevCategoryId) {
			patch.categoryId = snapshot.prevCategoryId;
		} else {
			patch.clearCategory = true;
		}
		patch.clearPlannedIncome = !snapshot.prevPlannedIncomeId;
	}
	if (snapshot.budgetMonthChanged) {
		if (snapshot.prevBudgetMonth) {
			patch.budgetMonth = snapshot.prevBudgetMonth;
		} else {
			patch.clearBudgetMonth = true;
		}
	}
	return patch;
}

export interface UndoLabelOptions {
	verb: 'categorize' | 'assign';
	count: number;
	merchantLabel?: string | null;
	targetLabel?: string | null;
}

/** Concise toast description, e.g. `Categorized "Starbucks" → Coffee`. */
export function buildUndoLabel(opts: UndoLabelOptions): string {
	const target = opts.targetLabel?.trim() || null;
	if (opts.count > 1) {
		const noun = `${opts.count} transactions`;
		const verb = opts.verb === 'assign' ? 'Assigned income to' : 'Categorized';
		return target ? `${verb} ${noun} → ${target}` : `Cleared categorization on ${noun}`;
	}
	const merchant = opts.merchantLabel?.trim();
	const quoted = merchant ? `"${merchant}"` : 'the transaction';
	if (!target) {
		return opts.verb === 'assign'
			? `Cleared income assignment on ${quoted}`
			: `Cleared category on ${quoted}`;
	}
	return opts.verb === 'assign'
		? `Assigned ${quoted} → ${target}`
		: `Categorized ${quoted} → ${target}`;
}

/**
 * True when an update payload actually changes the category or planned-income
 * assignment, so edits like notes or merchant cleanup do not raise the toast.
 */
export function hasCategoryAssignmentChanged(
	tx: Pick<TransactionItemModel, 'categoryId' | 'plannedIncomeId'>,
	payload: Partial<UpdateTransactionPayload>
): boolean {
	if (payload.clearCategory) return tx.categoryId !== null;
	if (payload.categoryId !== undefined && (payload.categoryId ?? null) !== tx.categoryId) {
		return true;
	}
	if (payload.clearPlannedIncome) return (tx.plannedIncomeId ?? null) !== null;
	if (
		payload.plannedIncomeId !== undefined &&
		(payload.plannedIncomeId ?? null) !== (tx.plannedIncomeId ?? null)
	) {
		return true;
	}
	return false;
}

/** Ctrl+Z / Cmd+Z (no Shift/Alt), ignored while the user is typing in a field. */
export function isUndoShortcutEvent(e: KeyboardEvent): boolean {
	if (!(e.metaKey || e.ctrlKey)) return false;
	if (e.shiftKey || e.altKey) return false;
	if (e.key.toLowerCase() !== 'z') return false;
	// The target may be window/document (no tagName) when the event was dispatched
	// at the top level, so only inspect real elements.
	const target = e.target as EventTarget | null;
	if (target && typeof target === 'object' && 'tagName' in target) {
		const el = target as HTMLElement;
		const tag = el.tagName;
		if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT') return false;
		if (el.isContentEditable) return false;
		// jsdom does not implement isContentEditable; the attribute check covers it.
		const contentEditableAttr = el.getAttribute('contenteditable');
		if (contentEditableAttr !== null && contentEditableAttr !== 'false') return false;
	}
	return true;
}