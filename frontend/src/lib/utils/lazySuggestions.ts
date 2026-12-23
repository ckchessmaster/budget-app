import { fetchCategorizationSuggestions } from '$lib/api/categorization';
import type { CategorizationSuggestion } from '$lib/types/categorization';

/** The minimal transaction shape the lazy-suggestion gate inspects. */
export interface LazySuggestionCandidate {
	id: string;
	categoryId?: string | null;
	plannedIncomeId?: string | null;
}

export type SuggestionCache = Record<string, CategorizationSuggestion[]>;

/**
 * Decides whether opening a transaction's detail drawer should trigger a one-shot
 * per-transaction suggestion fetch.
 *
 * The bulk monthly endpoint only returns suggestions for transactions that still need
 * them (uncategorized or needs_review), so an already-categorized transaction has no
 * cached entry and must be fetched explicitly by id when its drawer opens. The
 * requested ledger keeps repeats — reopening the same drawer, unrelated effect reruns —
 * from firing duplicate requests, including when a fetch comes back empty.
 */
export function shouldFetchSuggestionsFor(
	tx: LazySuggestionCandidate | null | undefined,
	cached: SuggestionCache | undefined,
	requested: Set<string>
): boolean {
	if (!tx) return false;
	if (requested.has(tx.id)) return false;
	const existing = cached?.[tx.id];
	if (existing && existing.length > 0) return false;
	return Boolean(tx.categoryId) || Boolean(tx.plannedIncomeId);
}

/**
 * Lazily fetches suggestions for the selected transaction once and merges the result
 * into the page cache. Best-effort by design: a failed fetch leaves the drawer without
 * suggestions rather than surfacing an error. The fetcher is injectable for tests.
 */
export async function ensureSuggestionsForSelected(
	month: string,
	tx: LazySuggestionCandidate | null | undefined,
	getCache: () => SuggestionCache,
	setCache: (next: SuggestionCache) => void,
	requested: Set<string>,
	fetcher: (month: string, transactionId: string) => Promise<SuggestionCache> = fetchCategorizationSuggestions
): Promise<void> {
	if (!tx || !shouldFetchSuggestionsFor(tx, getCache(), requested)) return;
	requested.add(tx.id);
	try {
		const res = await fetcher(month, tx.id);
		if (Object.keys(res).length > 0) {
			setCache({ ...getCache(), ...res });
		}
	} catch {
		// Swallowed: the drawer simply shows no suggestions for this transaction.
	}
}