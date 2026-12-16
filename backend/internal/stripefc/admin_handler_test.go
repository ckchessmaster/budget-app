package stripefc

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestRoundUSD_CombinedStripeCosts(t *testing.T) {
	instCost := roundUSD(float64(3) * monthlyCostPerInstitution)
	refCost := roundUSD(float64(7) * balanceRefreshUnitCostUSD)
	total := roundUSD(instCost + refCost)

	assert.Equal(t, 0.90, instCost)
	assert.Equal(t, 0.70, refCost)
	assert.Equal(t, 1.60, total)
}
