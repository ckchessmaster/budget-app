import { describe, expect, it, vi } from 'vitest';
import type { CategorizationSuggestion } from '$lib/types/categorization';
import {
	ensureSuggestionsForSelected,
	shouldFetchSuggestionsFor,
	type SuggestionCache
} from './lazySuggestions';

function makeSuggestion(name: string): CategorizationSuggestion {
	return {
		targetType: 'CATEGORY',
		categoryId: 'cat-1',
		name,
		groupName: 'Essentials',
		score: 0.9,
		reason: 'Used before'
	};
}

function makeTx(overrides: { id?: string; categoryId?: string | null; plannedIncomeId?: string | null } = {}) {
	return {
		id: overrides.id ?? 'tx-1',
		categoryId: 'categoryId' in overrides ? overrides.categoryId : 'cat-1',
		plannedIncomeId: overrides.plannedIncomeId ?? null
	};
}

describe('shouldFetchSuggestionsFor', () => {
	it('requests a fetch for an already-categorized transaction with no cached entry', () => {
		expect(shouldFetchSuggestionsFor(makeTx(), {}, new Set())).toBe(true);
	});

	it('skips transactions the bulk cache already covers', () => {
		const cache: SuggestionCache = { 'tx-1': [makeSuggestion('Groceries')] };
		expect(shouldFetchSuggestionsFor(makeTx(), cache, new Set())).toBe(false);
	});

	it('skips uncategorized transactions (the bulk endpoint covers them)', () => {
		const tx = makeTx({ categoryId: null, plannedIncomeId: null });
		expect(shouldFetchSuggestionsFor(tx, {}, new Set())).toBe(false);
	});

	it('requests a fetch for income-assigned transactions with no cached entry', () => {
		const tx = makeTx({ categoryId: null, plannedIncomeId: 'inc-paycheck' });
		expect(shouldFetchSuggestionsFor(tx, {}, new Set())).toBe(true);
	});

	it('skips transactions already requested this session, even when the fetch returned empty', () => {
		const requested = new Set(['tx-1']);
		expect(shouldFetchSuggestionsFor(makeTx(), {}, requested)).toBe(false);
	});

	it('skips a null selection', () => {
		expect(shouldFetchSuggestionsFor(null, {}, new Set())).toBe(false);
	});
});

describe('ensureSuggestionsForSelected', () => {
	it('fetches by id once and merges the result into the cache', async () => {
		const fetcher = vi.fn(async () => ({ 'tx-1': [makeSuggestion('Coffee Shops')] }));
		let cache: SuggestionCache = {};
		const requested = new Set<string>();

		await ensureSuggestionsForSelected('2026-12', makeTx(), () => cache, (next) => (cache = next), requested, fetcher);

		expect(fetcher).toHaveBeenCalledTimes(1);
		expect(fetcher).toHaveBeenCalledWith('2026-12', 'tx-1');
		expect(cache['tx-1'][0].name).toBe('Coffee Shops');
	});

	it('does not refetch when the transaction is already cached', async () => {
		const fetcher = vi.fn(async () => ({}));
		const cache: SuggestionCache = { 'tx-1': [makeSuggestion('Groceries')] };

		await ensureSuggestionsForSelected('2026-12', makeTx(), () => cache, () => {}, new Set(), fetcher);

		expect(fetcher).not.toHaveBeenCalled();
	});

	it('does not fetch for uncategorized transactions', async () => {
		const fetcher = vi.fn(async () => ({}));
		const tx = makeTx({ categoryId: null });

		await ensureSuggestionsForSelected('2026-12', tx, () => ({}), () => {}, new Set(), fetcher);

		expect(fetcher).not.toHaveBeenCalled();
	});

	it('dedupes repeat selections, including after an empty result', async () => {
		const fetcher = vi.fn(async () => ({}));
		const requested = new Set<string>();
		const tx = makeTx();

		await ensureSuggestionsForSelected('2026-12', tx, () => ({}), () => {}, requested, fetcher);
		await ensureSuggestionsForSelected('2026-12', tx, () => ({}), () => {}, requested, fetcher);

		expect(fetcher).toHaveBeenCalledTimes(1);
		expect(requested.has('tx-1')).toBe(true);
	});

	it('swallows fetch failures and leaves the cache untouched', async () => {
		const fetcher = vi.fn(async () => {
			throw new Error('network down');
		});
		let cache: SuggestionCache = {};
		const requested = new Set<string>();

		await expect(
			ensureSuggestionsForSelected('2026-12', makeTx(), () => cache, (next) => (cache = next), requested, fetcher)
		).resolves.toBeUndefined();

		expect(cache).toEqual({});
	});

	it('preserves existing cache entries when merging', async () => {
		const fetcher = vi.fn(async () => ({ 'tx-1': [makeSuggestion('Coffee Shops')] }));
		const cache: SuggestionCache = { 'tx-2': [makeSuggestion('Groceries')] };

		await ensureSuggestionsForSelected(
			'2026-12',
			makeTx(),
			() => cache,
			(next) => Object.assign(cache, next),
			new Set(),
			fetcher
		);

		expect(Object.keys(cache).sort()).toEqual(['tx-1', 'tx-2']);
	});
});