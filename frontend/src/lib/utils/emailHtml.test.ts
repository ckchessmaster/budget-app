import { describe, expect, it } from 'vitest';
import { prepareEmailHtmlForIframe } from './emailHtml';

function parse(html: string): Document {
	return new DOMParser().parseFromString(html, 'text/html');
}

function relTokens(el: Element): string[] {
	return (el.getAttribute('rel') ?? '').split(/\s+/).filter(Boolean);
}

describe('prepareEmailHtmlForIframe', () => {
	it('returns an empty string for empty input', () => {
		expect(prepareEmailHtmlForIframe('')).toBe('');
	});

	it('forces target="_blank" and rel="noopener noreferrer" on http(s) links without a target', () => {
		const out = prepareEmailHtmlForIframe(
			'<html><body><a href="https://www.amazon.com/gp/order">View order</a><a href="http://example.com/promo">Promo</a></body></html>'
		);
		const anchors = Array.from(parse(out).querySelectorAll('a'));
		expect(anchors).toHaveLength(2);
		for (const a of anchors) {
			expect(a.getAttribute('target')).toBe('_blank');
			expect(relTokens(a)).toEqual(expect.arrayContaining(['noopener', 'noreferrer']));
		}
	});

	it('rewrites _self, _parent, and _top targets to _blank and preserves existing rel tokens', () => {
		const out = prepareEmailHtmlForIframe(
			'<html><body>' +
				'<a href="https://a.example/order" target="_self">a</a>' +
				'<a href="https://b.example/order" target="_parent">b</a>' +
				'<a href="https://c.example/order" target="_top">c</a>' +
				'<a href="https://d.example/order" rel="nofollow">d</a>' +
				'</body></html>'
		);
		const anchors = Array.from(parse(out).querySelectorAll('a'));
		expect(anchors).toHaveLength(4);
		for (const a of anchors) {
			expect(a.getAttribute('target')).toBe('_blank');
			expect(relTokens(a)).toEqual(expect.arrayContaining(['noopener', 'noreferrer']));
		}
		expect(relTokens(anchors[3])).toContain('nofollow');
		expect(out).not.toContain('_self');
		expect(out).not.toContain('_parent');
		expect(out).not.toContain('_top');
	});

	it('forces new-tab behavior on protocol-relative links', () => {
		const out = prepareEmailHtmlForIframe('<html><body><a href="//example.com/path">x</a></body></html>');
		const a = parse(out).querySelector('a');
		expect(a?.getAttribute('href')).toBe('//example.com/path');
		expect(a?.getAttribute('target')).toBe('_blank');
		expect(relTokens(a ?? document.createElement('a'))).toEqual(
			expect.arrayContaining(['noopener', 'noreferrer'])
		);
	});

	it('keeps mailto links working without forcing a blank tab', () => {
		const out = prepareEmailHtmlForIframe(
			'<html><body><a href="mailto:support@example.com" target="_blank">Email support</a></body></html>'
		);
		const a = parse(out).querySelector('a');
		expect(a?.getAttribute('href')).toBe('mailto:support@example.com');
		expect(a?.hasAttribute('target')).toBe(false);
	});

	it('leaves in-document fragment links untouched', () => {
		const out = prepareEmailHtmlForIframe('<html><body><a href="#section">Jump</a></body></html>');
		const a = parse(out).querySelector('a');
		expect(a?.getAttribute('href')).toBe('#section');
		expect(a?.hasAttribute('target')).toBe(false);
	});

	it('strips href and target from dangerous schemes, including obfuscated ones', () => {
		const out = prepareEmailHtmlForIframe(
			'<html><body>' +
				'<a href="javascript:alert(1)" target="_blank">js</a>' +
				'<a href="java\tscript:alert(1)">obfuscated</a>' +
				'<a href="vbscript:msgbox(1)">vbs</a>' +
				'<a href="data:text/html;base64,PHNjcmlwdD5hbGVydCgxKTwvc2NyaXB0Pg==">data</a>' +
				'<a href="file:///etc/passwd">file</a>' +
				'</body></html>'
		);
		expect(out).not.toContain('javascript:');
		expect(out).not.toContain('vbscript:');
		expect(out).not.toContain('data:text/html');
		expect(out).not.toContain('file:');
		const anchors = Array.from(parse(out).querySelectorAll('a'));
		expect(anchors).toHaveLength(5);
		for (const a of anchors) {
			expect(a.hasAttribute('href')).toBe(false);
			expect(a.hasAttribute('target')).toBe(false);
		}
	});

	it('removes the target attribute from <base> tags', () => {
		const out = prepareEmailHtmlForIframe(
			'<html><head><base target="_self" href="https://cdn.example/"></head><body><a href="https://x.example/item">x</a></body></html>'
		);
		const doc = parse(out);
		const base = doc.querySelector('base');
		expect(base?.getAttribute('href')).toBe('https://cdn.example/');
		expect(base?.hasAttribute('target')).toBe(false);
	});

	it('applies the same rules to area links in image maps', () => {
		const out = prepareEmailHtmlForIframe(
			'<html><body><img src="map.png" usemap="#m" alt="map"><map name="m"><area href="https://example.com/region" alt="region"></map></body></html>'
		);
		const area = parse(out).querySelector('area');
		expect(area?.getAttribute('href')).toBe('https://example.com/region');
		expect(area?.getAttribute('target')).toBe('_blank');
		expect(relTokens(area ?? document.createElement('area'))).toEqual(
			expect.arrayContaining(['noopener', 'noreferrer'])
		);
	});

	it('leaves relative URLs and href-less anchors as-is', () => {
		const out = prepareEmailHtmlForIframe(
			'<html><body><a href="/orders/123">relative</a><a name="top">anchor</a></body></html>'
		);
		const doc = parse(out);
		const relative = doc.querySelector('a[href="/orders/123"]');
		expect(relative?.hasAttribute('target')).toBe(false);
		const named = doc.querySelector('a[name="top"]');
		expect(named?.hasAttribute('href')).toBe(false);
		expect(named?.hasAttribute('target')).toBe(false);
	});

	it('preserves the doctype, style blocks, and email markup', () => {
		const input =
			'<!DOCTYPE html><html><head><style>body{margin:0;font-family:Arial}</style></head><body><table><tr><td>Hello</td></tr></table></body></html>';
		const out = prepareEmailHtmlForIframe(input);
		expect(out.startsWith('<!DOCTYPE html>')).toBe(true);
		expect(out).toContain('<style>body{margin:0;font-family:Arial}</style>');
		expect(out).toContain('<td>Hello</td>');
	});
});