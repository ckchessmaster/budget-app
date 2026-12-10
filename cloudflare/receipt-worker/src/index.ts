export interface Env {
	WEBHOOK_URL: string;
	RECEIPT_WEBHOOK_SECRET: string;
}

/**
 * Free-tier-safe Cloudflare Email Worker.
 *
 * Streams the raw RFC 822 message body straight to the Budget App Go backend
 * (< 1 ms Worker CPU, staying well within the Workers Free 10 ms CPU limit)
 * so Go parses MIME parts and PDF/image attachments natively.
 */
export default {
	async email(message: ForwardableEmailMessage, env: Env, _ctx: ExecutionContext): Promise<void> {
		if (!env.WEBHOOK_URL || !env.RECEIPT_WEBHOOK_SECRET) {
			console.error('Receipt worker misconfigured: WEBHOOK_URL or RECEIPT_WEBHOOK_SECRET is missing');
			message.setReject('Receipt webhook is not configured');
			return;
		}

		const response = await fetch(env.WEBHOOK_URL, {
			method: 'POST',
			headers: {
				'Content-Type': 'message/rfc822',
				'X-Webhook-Secret': env.RECEIPT_WEBHOOK_SECRET,
				'X-Envelope-From': message.from,
				'X-Envelope-To': message.to
			},
			body: message.raw
		});

		if (!response.ok) {
			const errText = await response.text().catch(() => '');
			console.error(`Budget webhook failed (${response.status}): ${errText}`);
			// 401 means the shared secret is wrong: retrying will never succeed,
			// so bounce permanently and let the operator fix the configuration.
			if (response.status === 401) {
				message.setReject(`Upstream webhook rejected delivery (${response.status})`);
				return;
			}
			// 5xx (including Cloudflare 522 origin timeouts), 429, and network
			// errors are transient. Throwing makes Email Routing defer the
			// message with a temporary SMTP reply so the sender (Gmail) retries;
			// message.setReject here would bounce it permanently with 555.
			if (response.status >= 500 || response.status === 429) {
				throw new Error(`Budget webhook temporarily unavailable (${response.status}); will retry`);
			}
			// Other 4xx (malformed message, payload too large, ...) will fail the
			// same way on retry: log and drop instead of looping or bouncing.
		}
	}
};
