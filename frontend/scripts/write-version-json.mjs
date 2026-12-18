// Post-build step: emits build/version.json so open tabs can detect a new
// deployment without relying on the Service Worker lifecycle. The runtime
// container rewrites this file in 40-app-config.sh with the deployed APP_VERSION.
import { readFileSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const frontendRoot = join(dirname(fileURLToPath(import.meta.url)), '..');
const buildDir = join(frontendRoot, 'build');

const pkg = JSON.parse(readFileSync(join(frontendRoot, 'package.json'), 'utf8'));

const appVersion = process.env.APP_VERSION || pkg.version || 'dev';

// SvelteKit writes build/_app/version.json with the kit build hash.
let buildVersion = '';
try {
	const kitVersion = JSON.parse(readFileSync(join(buildDir, '_app', 'version.json'), 'utf8'));
	if (typeof kitVersion?.version === 'string') {
		buildVersion = kitVersion.version.trim();
	}
} catch {
	// Missing or malformed kit manifest: fall back to an empty build id. The
	// app-level update check still works via appVersion.
}

writeFileSync(
	join(buildDir, 'version.json'),
	`${JSON.stringify({ version: buildVersion, appVersion })}\n`
);
console.log(`[write-version-json] build/version.json -> ${JSON.stringify({ version: buildVersion, appVersion })}`);