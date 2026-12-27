import { describe, expect, it } from 'vitest';
import CCInterlockModalSrc from './CCInterlockModal.svelte?raw';
import CCInterlockBannerSrc from './CCInterlockBanner.svelte?raw';

// Guards against re-introducing Tailwind classes that name a theme token which does not
// exist in frontend/tailwind.config.ts. Tailwind silently emits nothing for an unknown
// class, so `bg-accent text-white` compiled to white text on a transparent background and
// no build or typecheck step caught it — only a visual review did.
//
// VALID must mirror theme.extend.colors in frontend/tailwind.config.ts.
const VALID = new Set([
	'canvas',
	'surface',
	'subtle',
	'surface-hover',
	'border',
	'ink-primary',
	'ink-secondary',
	'ink-muted',
	'accent-primary',
	'accent-primary-text',
	'accent-pop',
	'accent-tint',
	'status-good',
	'status-good-bg',
	'status-warn',
	'status-warn-bg',
	'status-danger',
	'status-danger-bg'
]);

// Non-color utilities that share a prefix with a color utility, plus Tailwind's built-in
// palette, which is always available regardless of the theme block.
const NON_COLOR =
	/^(xs|sm|base|lg|xl|2xl|center|left|right|justify|white|black|transparent|current|inherit|b|t|r|l|x|y)$|^(amber|slate|emerald|rose|sky|indigo|red|green|blue|gray|zinc|neutral|stone|violet|purple|fuchsia|pink|teal|cyan|lime|orange|yellow)-/;

const COLOR_PREFIXES = [
	'bg',
	'text',
	'border',
	'ring',
	'divide',
	'fill',
	'stroke',
	'from',
	'via',
	'to',
	'decoration',
	'caret',
	'outline',
	'placeholder'
];

function invalidColorTokens(source: string): string[] {
	const found = new Set<string>();
	for (const raw of source.split(/[\s"'`{}]+/)) {
		// Arbitrary values like text-[11px] are always valid; they bypass the theme entirely.
		if (/[[\]]/.test(raw)) continue;
		const token = raw.replace(/[.,;:()<>=!]/g, '');
		if (!token) continue;
		const base = token.split(':').pop() as string;
		const match = base.match(/^([a-z]+)-([a-z0-9-]+)$/);
		if (!match) continue;
		const [, prefix, name] = match;
		if (!COLOR_PREFIXES.includes(prefix)) continue;
		if (NON_COLOR.test(name)) continue;
		if (VALID.has(name)) continue;
		found.add(token);
	}
	return [...found].sort();
}

const SOURCES: Array<[string, string]> = [
	['CCInterlockModal.svelte', CCInterlockModalSrc],
	['CCInterlockBanner.svelte', CCInterlockBannerSrc]
];

describe('credit card interlock Tailwind tokens', () => {
	it.each(SOURCES)('%s only uses tokens defined in tailwind.config.ts', (_name, source) => {
		expect(invalidColorTokens(source)).toEqual([]);
	});

	// Named regressions: each of these compiled to no CSS at all.
	it.each(SOURCES)('%s does not use the invented surface/accent/status names', (_name, source) => {
		for (const bad of [
			'bg-surface-card',
			'bg-surface-panel',
			'bg-surface-muted',
			'border-line',
			'bg-accent ',
			'text-accent ',
			'text-status-ok',
			'bg-status-ok-bg'
		]) {
			expect(source).not.toContain(bad);
		}
		// bare `text-ink` is not a color (ink is a group); only ink-primary/-secondary/-muted are
		expect(source).not.toMatch(/\btext-ink\b(?![-\w])/);
	});
});