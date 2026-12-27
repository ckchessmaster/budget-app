const CONTROL_AND_SPACE_RE = /[\u0000-\u0020\u007f]+/g;
const SCHEME_RE = /^([a-z][a-z0-9+.-]*):/i;

function ensureRelTokens(el: Element): void {
	const existing = (el.getAttribute('rel') ?? '')
		.split(/\s+/)
		.map((token) => token.trim().toLowerCase())
		.filter(Boolean);
	const tokens = new Set(existing);
	tokens.add('noopener');
	tokens.add('noreferrer');
	el.setAttribute('rel', Array.from(tokens).join(' '));
}

function sanitizeLinkElement(el: Element): void {
	const rawHref = el.getAttribute('href');
	if (rawHref === null) return;

	const normalized = rawHref.replace(CONTROL_AND_SPACE_RE, '');
	if (normalized === '' || normalized.startsWith('#')) {
		return;
	}

	if (normalized.startsWith('//')) {
		el.setAttribute('target', '_blank');
		ensureRelTokens(el);
		return;
	}

	const schemeMatch = SCHEME_RE.exec(normalized);
	if (!schemeMatch) {
		// Relative non-fragment URL with no scheme; leave href as-is without forcing _blank.
		return;
	}

	const scheme = schemeMatch[1].toLowerCase();
	if (scheme === 'http' || scheme === 'https') {
		el.setAttribute('target', '_blank');
		ensureRelTokens(el);
		return;
	}

	if (scheme === 'mailto') {
		el.removeAttribute('target');
		return;
	}

	// Strip unsafe schemes (javascript:, vbscript:, data:, file:, blob:, etc.).
	el.removeAttribute('href');
	el.removeAttribute('target');
}

/**
 * Prepares untrusted email HTML for rendering inside a sandboxed `srcdoc` iframe
 * (`sandbox="allow-popups allow-popups-to-escape-sandbox"`).
 *
 * Uses DOMParser so markup is parsed inertly without executing scripts or loading
 * external resources. Preserves any leading doctype so email layouts remain in
 * standards mode.
 */
export function prepareEmailHtmlForIframe(rawHtml: string): string {
	if (!rawHtml) return '';

	const doc = new DOMParser().parseFromString(rawHtml, 'text/html');

	for (const base of doc.querySelectorAll('base[target]')) {
		base.removeAttribute('target');
	}

	for (const el of doc.querySelectorAll('a[href], area[href]')) {
		sanitizeLinkElement(el);
	}

	const doctype = doc.doctype
		? `<!DOCTYPE ${doc.doctype.name}${doc.doctype.publicId ? ` PUBLIC "${doc.doctype.publicId}"` : ''}${doc.doctype.systemId ? ` "${doc.doctype.systemId}"` : ''}>\n`
		: '';
	return `${doctype}${doc.documentElement.outerHTML}`;
}