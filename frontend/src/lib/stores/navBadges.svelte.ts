class NavBadgesStore {
	orphanedRulesCount = $state(0);
	unreviewedReceiptsCount = $state(0);

	setCounts(orphanedRulesCount: number, unreviewedReceiptsCount: number) {
		this.orphanedRulesCount = orphanedRulesCount;
		this.unreviewedReceiptsCount = unreviewedReceiptsCount;
	}

	reset() {
		this.orphanedRulesCount = 0;
		this.unreviewedReceiptsCount = 0;
	}
}

export const navBadges = new NavBadgesStore();
