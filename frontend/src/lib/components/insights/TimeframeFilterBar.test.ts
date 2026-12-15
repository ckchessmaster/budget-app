import { fireEvent, render } from '@testing-library/svelte';
import { describe, expect, it, vi } from 'vitest';
import TimeframeFilterBar from './TimeframeFilterBar.svelte';

describe('TimeframeFilterBar', () => {
	it('renders presets, active timeframe label, and triggers preset selection', async () => {
		const onSelectPreset = vi.fn();
		const onApplyCustom = vi.fn();

		const { getByTestId } = render(TimeframeFilterBar, {
			props: {
				preset: 'YTD',
				activeWindow: { preset: 'YTD', startDate: '2026-01-01', endDate: '2026-12-15' },
				loading: false,
				onSelectPreset,
				onApplyCustom
			}
		});

		expect(getByTestId('active-timeframe-label').textContent?.trim()).toBe('Jan 1 – Dec 15, 2026');
		expect(getByTestId('timeframe-btn-YTD').getAttribute('aria-pressed')).toBe('true');

		await fireEvent.click(getByTestId('timeframe-btn-3M'));
		expect(onSelectPreset).toHaveBeenCalledWith('3M');
	});

	it('validates custom date range and submits valid dates', async () => {
		const onSelectPreset = vi.fn();
		const onApplyCustom = vi.fn();

		const { getByTestId, getByLabelText, queryByTestId } = render(TimeframeFilterBar, {
			props: {
				preset: 'YTD',
				activeWindow: { preset: 'YTD', startDate: '2026-01-01', endDate: '2026-12-15' },
				loading: false,
				onSelectPreset,
				onApplyCustom
			}
		});

		await fireEvent.click(getByTestId('timeframe-btn-CUSTOM'));
		expect(getByTestId('custom-date-range-form')).toBeTruthy();

		await fireEvent.input(getByLabelText('Start Date'), { target: { value: '2026-08-01' } });
		await fireEvent.input(getByLabelText('End Date'), { target: { value: '2026-07-01' } });
		await fireEvent.click(getByTestId('apply-custom-range-btn'));

		expect(getByTestId('custom-range-error').textContent).toContain('Start date must be on or before end date');
		expect(onApplyCustom).not.toHaveBeenCalled();

		await fireEvent.input(getByLabelText('End Date'), { target: { value: '2026-09-30' } });
		await fireEvent.click(getByTestId('apply-custom-range-btn'));

		expect(queryByTestId('custom-range-error')).toBeNull();
		expect(onApplyCustom).toHaveBeenCalledWith('2026-08-01', '2026-09-30');
	});
});
