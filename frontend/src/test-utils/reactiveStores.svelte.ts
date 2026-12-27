// Test-only helpers that build store mocks with real Svelte 5 reactivity.
//
// Component tests normally mock `$lib/stores/*.svelte` with plain objects, but a
// plain object cannot re-run a component's `$effect` when a test mutates it after
// render (e.g. switching workspace mid-test). These factories are `.svelte.ts` so
// `$state` compiles, giving mocks the same tracking behavior as the real rune stores.

export function createReactiveWorkspaceMock(initials: {
	activeWorkspaceId?: string;
	currentRole?: string;
} = {}) {
	let activeWorkspaceId = $state(initials.activeWorkspaceId ?? 'ws-1');
	let currentRole = $state(initials.currentRole ?? 'owner');
	return {
		get activeWorkspaceId() {
			return activeWorkspaceId;
		},
		set activeWorkspaceId(next: string) {
			activeWorkspaceId = next;
		},
		get currentRole() {
			return currentRole;
		},
		set currentRole(next: string) {
			currentRole = next;
		},
		get isOwner() {
			return currentRole === 'owner';
		},
		get canEdit() {
			return currentRole === 'owner' || currentRole === 'member';
		}
	};
}

export function createReactiveDemoMock(initials: {
	isDemo?: boolean;
	dataVersion?: number;
} = {}) {
	let isDemo = $state(initials.isDemo ?? false);
	let dataVersion = $state(initials.dataVersion ?? 0);
	const base = {
		syncStatus: 'idle',
		syncMessage: '',
		simplefin: { connected: false },
		triggerSyncAndPoll: async () => null,
		load: async () => undefined
	};
	return {
		...base,
		get isDemo() {
			return isDemo;
		},
		set isDemo(next: boolean) {
			isDemo = next;
		},
		get dataVersion() {
			return dataVersion;
		},
		set dataVersion(next: number) {
			dataVersion = next;
		}
	};
}