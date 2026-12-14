export const DEFAULT_RETAILER_FILTER_QUERY =
	'from:(auto-confirm@amazon.com OR shipment-tracking@amazon.com OR order-update@walmart.com OR help@walmart.com OR orders@oe.target.com OR target.com OR orderconfirmation@costco.com OR privacy.com OR publix.com)';

function escapeXml(value: string): string {
	return value
		.replace(/&/g, '&amp;')
		.replace(/</g, '&lt;')
		.replace(/>/g, '&gt;')
		.replace(/"/g, '&quot;')
		.replace(/'/g, '&apos;');
}

/**
 * Generates a Gmail Filter export XML file matching major retailer receipt senders
 * and forwarding matching emails to the workspace's inbound receipt address.
 */
export function generateGmailFilterXml(forwardingAddress: string): string {
	const cleanAddress = forwardingAddress.trim();
	const escapedAddress = escapeXml(cleanAddress);
	const escapedQuery = escapeXml(DEFAULT_RETAILER_FILTER_QUERY);
	const nowIso = new Date().toISOString();

	return [
		"<?xml version='1.0' encoding='UTF-8'?>",
		"<feed xmlns='http://www.w3.org/2005/Atom' xmlns:apps='http://schemas.google.com/apps/2006'>",
		'\t<title>Mail Filters</title>',
		`\t<updated>${nowIso}</updated>`,
		'\t<entry>',
		"\t\t<category term='filter'></category>",
		'\t\t<title>Kingdon Finance Receipt Forwarding</title>',
		'\t\t<content></content>',
		`\t\t<apps:property name='hasTheWord' value='${escapedQuery}'/>`,
		`\t\t<apps:property name='forwardTo' value='${escapedAddress}'/>`,
		"\t\t<apps:property name='sizeOperator' value='s_sl'/>",
		"\t\t<apps:property name='sizeUnit' value='s_smb'/>",
		'\t</entry>',
		'</feed>',
		''
	].join('\n');
}
