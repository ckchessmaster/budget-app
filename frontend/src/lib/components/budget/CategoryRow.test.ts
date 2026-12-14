import { render, fireEvent } from '@testing-library/svelte';
import { describe, expect, it, vi } from 'vitest';
import CategoryRow from './CategoryRow.svelte';

describe('CategoryRow', () => {
	it('renders red overspent badge (-$20.00) without pending badge and fires onCoverClick without expanding drawer', async () => {
		const onCoverClick = vi.fn();
		const { getByTestId, getByText, queryByTestId } = render(CategoryRow, {
			props: {
				category: {
					id: 'cat-123',
					name: 'Groceries',
					groupName: 'Essentials',
					originalPlanned: 500,
					effectiveTarget: 500,
					spentCleared: 480,
					spentPending: 40,
					remaining: -20
				},
				onCoverClick
			}
		});

		expect(getByText('Groceries')).toBeTruthy();
		expect(queryByTestId('pending-badge')).toBeNull();

		const badge = getByTestId('overspent-badge');
		expect(badge.textContent).toContain('-$20.00');
		expect(badge.className).toContain('text-status-danger');

		await fireEvent.click(badge);
		expect(onCoverClick).toHaveBeenCalledTimes(1);
		expect(onCoverClick).toHaveBeenCalledWith('cat-123');
		expect(queryByTestId('inline-activity-drawer')).toBeNull();
	});

	it('renders slim variable progress bar with striped pending layer and original planned tick mark without pending pill', () => {
		const { getByTestId, queryByTestId } = render(CategoryRow, {
			props: {
				category: {
					id: 'cat-456',
					name: 'Dining Out',
					groupName: 'Lifestyle',
					originalPlanned: 300,
					effectiveTarget: 250,
					spentCleared: 100,
					spentPending: 25,
					remaining: 125
				},
				onCoverClick: vi.fn()
			}
		});

		expect(getByTestId('variable-progress-bar')).toBeTruthy();
		expect(getByTestId('bar-cleared')).toBeTruthy();
		const pendingBar = getByTestId('bar-pending');
		expect(pendingBar).toBeTruthy();
		expect(pendingBar.className).toContain('bg-pending-stripe');
		expect(getByTestId('bar-original-tick')).toBeTruthy();
		expect(queryByTestId('pending-badge')).toBeNull();
	});

	it('renders Due or Paid badge alongside the spend bar when targetDate is set, and always shows spend bar on regular categories', () => {
		const { getByTestId, unmount } = render(CategoryRow, {
			props: {
				category: {
					id: 'cat-rent',
					name: 'Rent/Mortgage',
					groupName: 'Essentials',
					targetDate: '2000-01-15',
					originalPlanned: 2000,
					effectiveTarget: 2000,
					spentCleared: 2000,
					spentPending: 0,
					remaining: 0
				},
				onCoverClick: vi.fn()
			}
		});

		expect(getByTestId('due-status-badge').textContent?.trim()).toBe('Paid');
		expect(getByTestId('variable-progress-bar')).toBeTruthy();
		unmount();

		const upcoming = render(CategoryRow, {
			props: {
				category: {
					id: 'cat-util',
					name: 'Utilities',
					groupName: 'Essentials',
					targetDate: '2000-01-28',
					originalPlanned: 180,
					effectiveTarget: 180,
					spentCleared: 0,
					spentPending: 0,
					remaining: 180
				},
				onCoverClick: vi.fn()
			}
		});

		expect(upcoming.getByTestId('due-status-badge').textContent?.trim()).toMatch(/^Due [A-Z][a-z]{2} \d+$/);
		expect(upcoming.getByTestId('variable-progress-bar')).toBeTruthy();
		upcoming.unmount();

		const noDue = render(CategoryRow, {
			props: {
				category: {
					id: 'cat-netflix',
					name: 'Netflix',
					groupName: 'Services',
					originalPlanned: 30,
					effectiveTarget: 30,
					spentCleared: 0,
					spentPending: 0,
					remaining: 30
				},
				onCoverClick: vi.fn()
			}
		});

		expect(noDue.queryByTestId('due-status-badge')).toBeNull();
		expect(noDue.getByTestId('variable-progress-bar')).toBeTruthy();
	});

	it('expands inline activity drawer with Edit Item action, hides inline Edit/Move buttons, and fires onSelectTransaction cleanly', async () => {
		const onCoverClick = vi.fn();
		const onEditClick = vi.fn();
		const onSelectTransaction = vi.fn();
		const { getByTestId, queryByTestId, queryByText, getByText } = render(CategoryRow, {
			props: {
				category: {
					id: 'cat-789',
					name: 'Groceries',
					groupName: 'Essentials',
					originalPlanned: 400,
					effectiveTarget: 400,
					spentCleared: 72.5,
					spentPending: 0,
					remaining: 327.5
				},
				transactions: [
					{
						id: 'tx-1:split-1',
						transactionId: 'tx-1',
						date: '2026-11-12',
						merchant: "Trader Joe's",
						accountName: 'Sapphire',
						amount: -72.5,
						status: 'POSTED'
					}
				],
				onCoverClick,
				onEditClick,
				onSelectTransaction
			}
		});

		expect(queryByText('Txns')).toBeNull();
		expect(queryByTestId('edit-category-btn')).toBeNull();
		expect(queryByTestId('move-category-btn')).toBeNull();
		expect(queryByTestId('inline-activity-drawer')).toBeNull();

		await fireEvent.click(getByTestId('category-row'));
		expect(getByTestId('inline-activity-drawer')).toBeTruthy();
		expect(getByText(/Nov 12 · Trader Joe's/)).toBeTruthy();
		expect(getByText('(Sapphire)')).toBeTruthy();
		expect(getByText('-$72.50')).toBeTruthy();

		await fireEvent.click(getByTestId('drawer-edit-btn'));
		expect(onEditClick).toHaveBeenCalledTimes(1);
		expect(onEditClick).toHaveBeenCalledWith('cat-789');

		await fireEvent.click(getByTestId('inline-activity-btn'));
		expect(onSelectTransaction).toHaveBeenCalledTimes(1);
		expect(onSelectTransaction).toHaveBeenCalledWith('tx-1');
		// Clicking a transaction line item should not collapse the drawer
		expect(getByTestId('inline-activity-drawer')).toBeTruthy();

		await fireEvent.click(getByTestId('category-row'));
		expect(queryByTestId('inline-activity-drawer')).toBeNull();
	});

	it('shows empty state inside expanded inline activity drawer when no transactions exist', async () => {
		const { getByTestId, getByText } = render(CategoryRow, {
			props: {
				category: {
					id: 'cat-empty',
					name: 'Personal Care',
					originalPlanned: 100,
					effectiveTarget: 100,
					spentCleared: 0,
					spentPending: 0,
					remaining: 100
				},
				onCoverClick: vi.fn()
			}
		});

		await fireEvent.click(getByTestId('category-row'));
		expect(getByTestId('inline-activity-drawer')).toBeTruthy();
		expect(getByText('No tracked transactions yet.')).toBeTruthy();
	});

	it('omits inline planned column and reveals math breakdown inside expanded drawer', async () => {
		const onEditClick = vi.fn();
		const { getByTestId, queryByTestId } = render(CategoryRow, {
			props: {
				category: {
					id: 'cat-inline',
					name: 'Groceries',
					originalPlanned: 500,
					effectiveTarget: 500,
					spentCleared: 100,
					spentPending: 0,
					remaining: 400
				},
				onCoverClick: vi.fn(),
				onEditClick,
				onUpdatePlanned: vi.fn()
			}
		});

		expect(queryByTestId('inline-planned-btn')).toBeNull();
		expect(queryByTestId('inline-activity-drawer')).toBeNull();

		await fireEvent.click(getByTestId('category-row'));
		expect(getByTestId('inline-math-breakdown').textContent).toContain('Planned $500.00');
	});

	it('displays spent amount when displayMode is spent', () => {
		const { getByTestId } = render(CategoryRow, {
			props: {
				category: {
					id: 'cat-spent',
					name: 'Dining Out',
					originalPlanned: 200,
					effectiveTarget: 200,
					spentCleared: 75,
					spentPending: 25,
					remaining: 100
				},
				displayMode: 'spent',
				onCoverClick: vi.fn()
			}
		});

		expect(getByTestId('status-badge').textContent?.trim()).toBe('$100.00');
	});

	it('distinguishes category drag-and-drop reordering from transaction drops', async () => {
		const onReorderCategory = vi.fn().mockResolvedValue(undefined);
		const onDropTransaction = vi.fn().mockResolvedValue(undefined);

		const { getByTestId } = render(CategoryRow, {
			props: {
				category: {
					id: 'cat-target',
					name: 'Utilities',
					originalPlanned: 150,
					effectiveTarget: 150,
					spentCleared: 0,
					spentPending: 0,
					remaining: 150
				},
				onCoverClick: vi.fn(),
				onReorderCategory,
				onDropTransaction
			}
		});

		expect(getByTestId('category-drag-handle')).toBeTruthy();
		const container = getByTestId('category-row-container');

		await fireEvent.drop(container, {
			dataTransfer: {
				getData: (type: string) =>
					type === 'application/x-budget-category-id' ? 'cat-source' : ''
			}
		});
		expect(onReorderCategory).toHaveBeenCalledWith('cat-source', 'cat-target', 'before');
		expect(onDropTransaction).not.toHaveBeenCalled();

		await fireEvent.drop(container, {
			dataTransfer: {
				getData: (type: string) => (type === 'application/x-budget-tx-id' ? 'tx-99' : '')
			}
		});
		expect(onDropTransaction).toHaveBeenCalledWith('tx-99', 'cat-target');
	});

	it('uses a soft highlight without outlines and resists child dragleave flicker', async () => {
		const { getByTestId } = render(CategoryRow, {
			props: {
				category: {
					id: 'cat-soft',
					name: 'Groceries',
					originalPlanned: 300,
					effectiveTarget: 300,
					spentCleared: 0,
					spentPending: 0,
					remaining: 300
				},
				onCoverClick: vi.fn(),
				onDropTransaction: vi.fn()
			}
		});

		const container = getByTestId('category-row-container');
		const row = getByTestId('category-row');

		await fireEvent.dragOver(container, {
			dataTransfer: { types: ['application/x-budget-tx-id'] }
		});
		expect(container.className).toContain('bg-accent-tint');
		expect(container.className).not.toContain('ring-2');
		expect(container.className).not.toContain('border-t-2');

		// Moving pointer onto a child inside the container must not clear the soft highlight
		const childDragLeave = new Event('dragleave', { bubbles: true });
		Object.defineProperty(childDragLeave, 'relatedTarget', { value: row });
		await fireEvent(container, childDragLeave);
		expect(container.className).toContain('bg-accent-tint');

		// Leaving the container entirely clears the highlight
		const outsideDragLeave = new Event('dragleave', { bubbles: true });
		Object.defineProperty(outsideDragLeave, 'relatedTarget', { value: document.body });
		await fireEvent(container, outsideDragLeave);
		expect(container.className).not.toContain('bg-accent-tint');
	});

	it('renders organize mode step buttons and group switcher with boundary disabled states', async () => {
		const onMoveCategoryStep = vi.fn().mockResolvedValue(undefined);
		const onMoveCategoryToGroup = vi.fn().mockResolvedValue(undefined);

		const { getByTestId } = render(CategoryRow, {
			props: {
				category: {
					id: 'cat-org',
					name: 'Internet',
					groupName: 'Essentials',
					originalPlanned: 80,
					effectiveTarget: 80,
					spentCleared: 0,
					spentPending: 0,
					remaining: 80
				},
				organizeMode: true,
				isFirstInGroup: true,
				isLastInGroup: false,
				availableGroups: ['Essentials', 'Lifestyle', 'Savings'],
				onCoverClick: vi.fn(),
				onMoveCategoryStep,
				onMoveCategoryToGroup
			}
		});

		const upBtn = getByTestId('move-category-up-btn') as HTMLButtonElement;
		const downBtn = getByTestId('move-category-down-btn') as HTMLButtonElement;
		expect(upBtn.disabled).toBe(true);
		expect(downBtn.disabled).toBe(false);

		await fireEvent.click(downBtn);
		expect(onMoveCategoryStep).toHaveBeenCalledWith('cat-org', 'down');

		const select = getByTestId('move-category-group-select') as HTMLSelectElement;
		await fireEvent.change(select, { target: { value: 'Lifestyle' } });
		expect(onMoveCategoryToGroup).toHaveBeenCalledWith('cat-org', 'Lifestyle');
	});

	it('renders combined Fund · Account label, prior/spent metadata, goal bar, and does not mark fund overspent when balance >= 0', () => {
		const { getByTestId, queryByTestId } = render(CategoryRow, {
			props: {
				category: {
					id: 'cat-vac',
					name: 'Vacation Fund',
					groupName: 'Savings',
					rolloverMode: 'ROLLOVER_BALANCE',
					carryoverBalance: 1000,
					targetAmount: 2000,
					originalPlanned: 200,
					effectiveTarget: 200,
					spentCleared: 400,
					spentPending: 0,
					remaining: 800
				},
				heldInAccountName: 'Ally HYSA',
				groupColor: {
					name: 'Emerald',
					stroke: '#10b981',
					dotClass: 'bg-emerald-500',
					textClass: 'text-emerald-600',
					ringClass: 'ring-emerald-500/40'
				},
				embedded: true,
				onCoverClick: vi.fn()
			}
		});

		expect(getByTestId('fund-badge').textContent?.trim()).toBe('Fund · Ally HYSA');
		expect(getByTestId('fund-meta-line').textContent).toContain('Prior $1,000.00');
		expect(getByTestId('fund-meta-line').textContent).toContain('Spent $400.00');
		expect(queryByTestId('overspent-badge')).toBeNull();
		expect(getByTestId('status-badge').textContent?.replace(/\s+/g, ' ').trim()).toBe('$800.00 left');
		expect(getByTestId('fund-goal-progress-bar')).toBeTruthy();
		expect(getByTestId('fund-goal-fill').getAttribute('style')).toContain('width: 40%');
	});

	it('renders reverse spend tank bar and left badge for Funds without a goal, even in spent displayMode', () => {
		const { getByTestId } = render(CategoryRow, {
			props: {
				category: {
					id: 'cat-med',
					name: 'Medical Expenses',
					groupName: 'Savings',
					rolloverMode: 'ROLLOVER_BALANCE',
					carryoverBalance: 500,
					originalPlanned: 100,
					effectiveTarget: 100,
					spentCleared: 150,
					spentPending: 0,
					remaining: 450
				},
				displayMode: 'spent',
				onCoverClick: vi.fn()
			}
		});

		expect(getByTestId('status-badge').textContent?.replace(/\s+/g, ' ').trim()).toBe('$450.00 left');
		expect(getByTestId('fund-tank-progress-bar')).toBeTruthy();
		expect(getByTestId('fund-tank-fill').getAttribute('style')).toContain('width: 75%');
	});

	it('renders Move Money and math breakdown with inline moves and Undo inside expanded drawer', async () => {
		const onUndoReallocation = vi.fn().mockResolvedValue(undefined);
		const onMoveClick = vi.fn();

		const { getByTestId, queryByTestId, getByText } = render(CategoryRow, {
			props: {
				category: {
					id: 'cat-gas',
					name: 'Gas/Tolls',
					originalPlanned: 200,
					netTransfer: -89.71,
					effectiveTarget: 110.29,
					spentCleared: 110.29,
					spentPending: 0,
					remaining: 0
				},
				reallocations: [
					{
						id: 'realloc-1',
						yearMonth: '2026-11-01',
						sourceType: 'CATEGORY',
						fromCategoryId: 'cat-gas',
						fromCategoryName: 'Gas/Tolls',
						toCategoryId: 'cat-groc',
						toCategoryName: 'Groceries',
						amount: 89.71,
						reason: 'Cover Groceries overspend',
						createdAt: '2026-11-23T12:00:00Z'
					}
				],
				onCoverClick: vi.fn(),
				onMoveClick,
				onUpdatePlanned: vi.fn(),
				onUndoReallocation
			}
		});

		expect(queryByTestId('inline-planned-btn')).toBeNull();
		expect(queryByTestId('net-transfer-sublabel')).toBeNull();
		expect(queryByTestId('move-category-btn')).toBeNull();

		await fireEvent.click(getByTestId('category-row'));
		expect(getByTestId('inline-math-breakdown').textContent).toContain('Planned $200.00');
		expect(getByTestId('inline-budget-moves').textContent).toContain('To Groceries');
		expect(getByText('-$89.71')).toBeTruthy();

		await fireEvent.click(getByTestId('drawer-move-btn'));
		expect(onMoveClick).toHaveBeenCalledWith('cat-gas');

		await fireEvent.click(getByTestId('undo-move-btn'));
		expect(onUndoReallocation).toHaveBeenCalledWith('realloc-1');
	});

	it('renders non-interactive overspent badge when readOnly and deferred label when deficitDeferred', () => {
		const { getByTestId, rerender } = render(CategoryRow, {
			props: {
				category: {
					id: 'cat-1',
					name: 'Groceries',
					originalPlanned: 100,
					effectiveTarget: 100,
					spentCleared: 150,
					spentPending: 0,
					remaining: -50
				},
				readOnly: true,
				onCoverClick: vi.fn()
			}
		});

		const roBadge = getByTestId('overspent-badge');
		expect(roBadge.tagName).toBe('SPAN');
		expect(roBadge.textContent).not.toContain('Cover');

		rerender({
			category: {
				id: 'cat-1',
				name: 'Groceries',
				originalPlanned: 100,
				effectiveTarget: 100,
				spentCleared: 150,
				spentPending: 0,
				remaining: -50
			},
			readOnly: false,
			deficitDeferred: true,
			onCoverClick: vi.fn()
		});

		const defBadge = getByTestId('overspent-badge');
		expect(defBadge.tagName).toBe('BUTTON');
		expect(defBadge.textContent).toContain('Deferred');
	});

	it('scopes due date label and due-soon highlight to the selected yearMonth', () => {
		vi.useFakeTimers();
		vi.setSystemTime(new Date(2026, 11, 14, 12, 0, 0));

		try {
			const future = render(CategoryRow, {
				props: {
					category: {
						id: 'cat-future',
						name: 'Rent/Mortgage',
						groupName: 'Essentials',
						targetDate: '2026-12-15',
						originalPlanned: 2000,
						effectiveTarget: 2000,
						spentCleared: 0,
						spentPending: 0,
						remaining: 2000
					},
					yearMonth: '2027-01',
					onCoverClick: vi.fn()
				}
			});

			const futureBadge = future.getByTestId('due-status-badge');
			expect(futureBadge.textContent?.trim()).toBe('Due Jan 15');
			expect(futureBadge.className).not.toContain('bg-amber');
			expect(futureBadge.className).not.toContain('text-status-warn');
			future.unmount();

			const shortFeb = render(CategoryRow, {
				props: {
					category: {
						id: 'cat-feb',
						name: 'Utilities',
						groupName: 'Essentials',
						targetDate: '2026-01-31',
						originalPlanned: 150,
						effectiveTarget: 150,
						spentCleared: 0,
						spentPending: 0,
						remaining: 150
					},
					yearMonth: '2027-02',
					onCoverClick: vi.fn()
				}
			});
			expect(shortFeb.getByTestId('due-status-badge').textContent?.trim()).toBe('Due Feb 28');
			shortFeb.unmount();

			const leapFeb = render(CategoryRow, {
				props: {
					category: {
						id: 'cat-leap',
						name: 'Utilities',
						groupName: 'Essentials',
						targetDate: '2026-01-31',
						originalPlanned: 150,
						effectiveTarget: 150,
						spentCleared: 0,
						spentPending: 0,
						remaining: 150
					},
					yearMonth: '2028-02',
					onCoverClick: vi.fn()
				}
			});
			expect(leapFeb.getByTestId('due-status-badge').textContent?.trim()).toBe('Due Feb 29');
			leapFeb.unmount();

			const past = render(CategoryRow, {
				props: {
					category: {
						id: 'cat-past',
						name: 'Internet',
						groupName: 'Essentials',
						targetDate: '2026-12-15',
						originalPlanned: 80,
						effectiveTarget: 80,
						spentCleared: 0,
						spentPending: 0,
						remaining: 80
					},
					yearMonth: '2026-06',
					onCoverClick: vi.fn()
				}
			});
			expect(past.getByTestId('due-status-badge').textContent?.trim()).toBe('Due Jun 15');
			past.unmount();
		} finally {
			vi.useRealTimers();
		}
	});
});
