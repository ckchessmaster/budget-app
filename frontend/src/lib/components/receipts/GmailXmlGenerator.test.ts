import { describe, it, expect } from 'vitest';
import {
	DEFAULT_RETAILER_FILTER_QUERY,
	generateGmailFilterXml
} from './GmailXmlGenerator';

describe('GmailXmlGenerator', () => {
	it('generates valid Gmail filter XML starting with UTF-8 header and containing the forwarding alias', () => {
		const alias = 'w_789fab12@receipts.example.com';
		const xml = generateGmailFilterXml(alias);

		expect(xml.startsWith("<?xml version='1.0' encoding='UTF-8'?>")).toBe(true);
		expect(xml).toContain("xmlns:apps='http://schemas.google.com/apps/2006'");
		expect(xml).toContain(`<apps:property name='forwardTo' value='${alias}'/>`);
		expect(xml).toContain('auto-confirm@amazon.com');
		expect(xml).toContain('order-update@walmart.com');
		expect(xml).toContain('target.com');
		expect(xml).toContain('privacy.com');
		expect(xml).toContain('publix.com');
		expect(DEFAULT_RETAILER_FILTER_QUERY).toContain('amazon.com');
	});

	it('XML-escapes special characters in the forwarding address', () => {
		const xml = generateGmailFilterXml(`w_1234&'<>@receipts.example.com`);
		expect(xml).toContain("value='w_1234&amp;&apos;&lt;&gt;@receipts.example.com'");
	});
});
