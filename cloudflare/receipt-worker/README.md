# Budget App Cloudflare Email Worker

Free-tier-safe Cloudflare Email Worker (`$0/month` on Cloudflare Email Routing + Workers Free plan) that forwards inbound receipt emails as raw `message/rfc822` streams to `/api/v1/webhooks/receipts`.

Because the Worker streams `message.raw` without parsing MIME in JavaScript, it uses `< 1 ms` of CPU per email and stays well inside the Workers Free 10 ms CPU limit, while the Go backend handles MIME decoding, Gmail verification interception, and attachment extraction.

## Setup Steps

1. **Enable Cloudflare Email Routing** on your domain (or subdomain such as `receipts.example.com`) in the Cloudflare dashboard.
2. **Generate a shared webhook secret** (e.g. `openssl rand -hex 32`) and configure it in **both**:
   - Your Budget App Helm release (`receipts.enabled=true`, `receipts.domain=receipts.example.com`, and `receipts.existingSecret` or `receipts.webhookSecret`), and
   - This Cloudflare Worker:
     ```bash
     cd cloudflare/receipt-worker
     npm install
     # Update WEBHOOK_URL in wrangler.toml to https://your-budget-host/api/v1/webhooks/receipts
     npx wrangler secret put RECEIPT_WEBHOOK_SECRET
     npx wrangler deploy
     ```
3. **Create a Catch-All Email Routing rule** in Cloudflare:
   - **Email Routing -> Routing rules -> Catch-all address**
   - Action: **Send to a Worker** -> `budget-receipt-worker`
   - Status: **Enabled**
4. **Verify in Budget App**:
   - Open **Settings** in Budget App to copy your workspace alias (`w_<8hex>@receipts.example.com`) and download the Gmail filter `.xml` file.
   - When you add the forwarding address in Gmail, Gmail sends a confirmation email from `forwarding-noreply@google.com` which Budget App intercepts and displays in Settings.

## Development & Testing

```bash
cd cloudflare/receipt-worker
npm install
npm run typecheck
npm test
```

## Delivery & Retry Behavior

- **`2xx`**: Accepted.
- **`401`**: Permanently rejected via `message.setReject(...)` (shared `RECEIPT_WEBHOOK_SECRET` mismatch; retrying will not succeed).
- **`5xx` (including Cloudflare `522`), `429`, or network errors**: Throws an error so Cloudflare Email Routing returns a temporary SMTP failure and the sending MTA (e.g. Gmail) retries later instead of permanently bouncing with `555`.
- **Other `4xx` (`400`, `413`, etc.)**: Logged and dropped without retrying or bouncing.

## Troubleshooting `522` Origin Timeouts

HTTP `522` means Cloudflare's edge could not complete a TCP connection to the origin behind `WEBHOOK_URL`. Check:

1. **Cloudflare DNS / Origin IP**: If `budget.<domain>` uses a proxied `A` record, verify it matches your current public WAN IP and that port `443` is forwarded to your ingress controller (allowing Cloudflare edge IPs).
2. **Cloudflare Tunnel (`cloudflared`)**: If your homelab does not expose port `443` directly, route `WEBHOOK_URL` through an active Cloudflare Tunnel pointing to your cluster ingress or backend service.
3. **Redeploy after worker changes**: Run `npx wrangler deploy` from `cloudflare/receipt-worker` so updated retry handling is live.
