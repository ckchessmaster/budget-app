package activities

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

func TestFindTransferPairs(t *testing.T) {
	checkingID := uuid.New()
	savingsID := uuid.New()
	outID := uuid.New()
	inID := uuid.New()
	baseDate := time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)

	t.Run("pairs -$500 checking and +$500 savings 1 day apart", func(t *testing.T) {
		pairs := FindTransferPairs([]TxRecord{
			{
				ID:              outID,
				AccountID:       checkingID,
				Amount:          decimal.NewFromFloat(-500.00),
				TransactionDate: baseDate,
			},
			{
				ID:              inID,
				AccountID:       savingsID,
				Amount:          decimal.NewFromFloat(500.00),
				TransactionDate: baseDate.AddDate(0, 0, 1),
			},
		})
		if len(pairs) != 1 {
			t.Fatalf("expected 1 pair, got %d", len(pairs))
		}
		if pairs[0].OutflowID != outID || pairs[0].InflowID != inID {
			t.Fatalf("unexpected pair: %+v", pairs[0])
		}
	})

	t.Run("ignores non-transfer pairs more than 3 days apart", func(t *testing.T) {
		pairs := FindTransferPairs([]TxRecord{
			{
				ID:              outID,
				AccountID:       checkingID,
				Amount:          decimal.NewFromFloat(-500.00),
				TransactionDate: baseDate,
			},
			{
				ID:              inID,
				AccountID:       savingsID,
				Amount:          decimal.NewFromFloat(500.00),
				TransactionDate: baseDate.AddDate(0, 0, 5),
			},
		})
		if len(pairs) != 0 {
			t.Fatalf("expected 0 pairs, got %d", len(pairs))
		}
	})
}

func TestVenmoTransferScenarios(t *testing.T) {
	checkingID := uuid.New()
	venmoID := uuid.New()
	// Friday 2026-11-13 -> Friday 2026-11-20 is 5 business days (7 calendar days).
	friday := time.Date(2026, 11, 13, 0, 0, 0, 0, time.UTC)
	nextFriday := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	tooLate := time.Date(2026, 11, 23, 0, 0, 0, 0, time.UTC) // 6 business days

	t.Run("Scenario 1: paid from existing Venmo balance stays unlinked expense", func(t *testing.T) {
		p2pID := uuid.New()
		pairs, passThroughs := FindTransferAndPassThroughMatches([]TransferCandidateRecord{
			{
				ID:              p2pID,
				AccountID:       venmoID,
				AccountName:     "Venmo - Personal",
				InstitutionName: "Venmo",
				Amount:          decimal.RequireFromString("-25.00"),
				MerchantRaw:     "@friend Dinner",
				TransactionDate: friday,
			},
		})
		if len(pairs) != 0 || len(passThroughs) != 0 {
			t.Fatalf("expected no transfer match, got pairs=%d passThroughs=%d", len(pairs), len(passThroughs))
		}
	})

	t.Run("Scenario 2a: bank-funded Venmo with explicit +$25 funding leg pairs opposite signs within 5 business days", func(t *testing.T) {
		chkOut := uuid.New()
		venmoIn := uuid.New()
		venmoP2P := uuid.New()
		pairs, passThroughs := FindTransferAndPassThroughMatches([]TransferCandidateRecord{
			{
				ID:              chkOut,
				AccountID:       checkingID,
				AccountName:     "Chase Checking",
				Amount:          decimal.RequireFromString("-25.00"),
				MerchantRaw:     "VENMO PAYMENT",
				TransactionDate: friday,
			},
			{
				ID:              venmoIn,
				AccountID:       venmoID,
				AccountName:     "Venmo - Personal",
				InstitutionName: "Venmo",
				Amount:          decimal.RequireFromString("25.00"),
				MerchantRaw:     "Add funds from Chase",
				PlaidPFC:        "TRANSFER_IN",
				TransactionDate: nextFriday,
			},
			{
				ID:              venmoP2P,
				AccountID:       venmoID,
				AccountName:     "Venmo - Personal",
				InstitutionName: "Venmo",
				Amount:          decimal.RequireFromString("-25.00"),
				MerchantRaw:     "@friend Dinner",
				TransactionDate: friday,
			},
		})
		if len(pairs) != 1 || len(passThroughs) != 0 {
			t.Fatalf("expected 1 opposite-sign pair and 0 pass-throughs, got pairs=%d passThroughs=%d", len(pairs), len(passThroughs))
		}
		if pairs[0].OutflowID != chkOut || pairs[0].InflowID != venmoIn {
			t.Fatalf("unexpected pair: %+v", pairs[0])
		}
	})

	t.Run("Scenario 2b: bank-funded Venmo pass-through without +$25 leg creates synthetic transfer and leaves P2P expense", func(t *testing.T) {
		chkOut := uuid.New()
		venmoP2P := uuid.New()
		pairs, passThroughs := FindTransferAndPassThroughMatches([]TransferCandidateRecord{
			{
				ID:              chkOut,
				AccountID:       checkingID,
				AccountName:     "Chase Checking",
				Amount:          decimal.RequireFromString("-25.00"),
				MerchantRaw:     "PAYPAL *VENMO",
				TransactionDate: nextFriday,
			},
			{
				ID:              venmoP2P,
				AccountID:       venmoID,
				AccountName:     "Venmo - Personal",
				InstitutionName: "Venmo",
				Amount:          decimal.RequireFromString("-25.00"),
				MerchantRaw:     "@friend Dinner",
				TransactionDate: friday,
			},
		})
		if len(pairs) != 0 || len(passThroughs) != 1 {
			t.Fatalf("expected 0 pairs and 1 passThrough, got pairs=%d passThroughs=%d", len(pairs), len(passThroughs))
		}
		if passThroughs[0].BankOutflowID != chkOut || passThroughs[0].VenmoP2PTxID != venmoP2P || !passThroughs[0].Amount.Equal(decimal.RequireFromString("25.00")) {
			t.Fatalf("unexpected pass-through: %+v", passThroughs[0])
		}
	})

	t.Run("Scenario 3: split-funded ($15 checking vs $25 Venmo P2P) does not false-pair", func(t *testing.T) {
		chkOut := uuid.New()
		venmoP2P := uuid.New()
		pairs, passThroughs := FindTransferAndPassThroughMatches([]TransferCandidateRecord{
			{
				ID:              chkOut,
				AccountID:       checkingID,
				AccountName:     "Chase Checking",
				Amount:          decimal.RequireFromString("-15.00"),
				MerchantRaw:     "VENMO PAYMENT",
				TransactionDate: friday,
			},
			{
				ID:              venmoP2P,
				AccountID:       venmoID,
				AccountName:     "Venmo - Personal",
				InstitutionName: "Venmo",
				Amount:          decimal.RequireFromString("-25.00"),
				MerchantRaw:     "@friend Dinner",
				TransactionDate: friday,
			},
		})
		if len(pairs) != 0 || len(passThroughs) != 0 {
			t.Fatalf("expected no auto match for split-funded payment, got pairs=%d passThroughs=%d", len(pairs), len(passThroughs))
		}
	})

	t.Run("Scenario 4: cash-out pairs -$100 Standard Transfer with +$100 VENMO CASHOUT", func(t *testing.T) {
		venmoOut := uuid.New()
		chkIn := uuid.New()
		pairs, passThroughs := FindTransferAndPassThroughMatches([]TransferCandidateRecord{
			{
				ID:              venmoOut,
				AccountID:       venmoID,
				AccountName:     "Venmo - Personal",
				InstitutionName: "Venmo",
				Amount:          decimal.RequireFromString("-100.00"),
				MerchantRaw:     "Standard Transfer",
				TransactionDate: friday,
			},
			{
				ID:              chkIn,
				AccountID:       checkingID,
				AccountName:     "Chase Checking",
				Amount:          decimal.RequireFromString("100.00"),
				MerchantRaw:     "VENMO CASHOUT",
				TransactionDate: nextFriday,
			},
		})
		if len(pairs) != 1 || len(passThroughs) != 0 {
			t.Fatalf("expected 1 cashout pair, got pairs=%d passThroughs=%d", len(pairs), len(passThroughs))
		}
		if pairs[0].OutflowID != venmoOut || pairs[0].InflowID != chkIn {
			t.Fatalf("unexpected cashout pair: %+v", pairs[0])
		}
	})

	t.Run("rejects matches beyond 5 business days", func(t *testing.T) {
		pairs, passThroughs := FindTransferAndPassThroughMatches([]TransferCandidateRecord{
			{
				ID:              uuid.New(),
				AccountID:       venmoID,
				AccountName:     "Venmo - Personal",
				Amount:          decimal.RequireFromString("-100.00"),
				MerchantRaw:     "Standard Transfer",
				TransactionDate: friday,
			},
			{
				ID:              uuid.New(),
				AccountID:       checkingID,
				AccountName:     "Chase Checking",
				Amount:          decimal.RequireFromString("100.00"),
				MerchantRaw:     "VENMO CASHOUT",
				TransactionDate: tooLate,
			},
		})
		if len(pairs) != 0 || len(passThroughs) != 0 {
			t.Fatalf("expected 0 matches outside 5 business days, got pairs=%d passThroughs=%d", len(pairs), len(passThroughs))
		}
	})

	t.Run("replaces synthetic transfer when real funding leg arrives later", func(t *testing.T) {
		chkOut := uuid.New()
		synID := uuid.New()
		realID := uuid.New()
		reps := FindSyntheticReplacements(
			[]TransferCandidateRecord{
				{
					ID:              realID,
					AccountID:       venmoID,
					AccountName:     "Venmo - Personal",
					Amount:          decimal.RequireFromString("25.00"),
					MerchantRaw:     "Bank Funding",
					TransactionDate: friday.AddDate(0, 0, 1),
				},
			},
			[]TransferCandidateRecord{
				{
					ID:                  synID,
					AccountID:           venmoID,
					Amount:              decimal.RequireFromString("25.00"),
					TransactionDate:     friday,
					IsSyntheticTransfer: true,
					TransferLinkedTxID:  &chkOut,
				},
			},
		)
		if len(reps) != 1 || reps[0].SyntheticTxID != synID || reps[0].RealVenmoTxID != realID || reps[0].BankOutflowID != chkOut {
			t.Fatalf("unexpected synthetic replacements: %+v", reps)
		}
	})
}

func TestDebtPaydownPaymentPairDetection(t *testing.T) {
	checkingID := uuid.New()
	savingsID := uuid.New()
	debtCardID := uuid.New()
	payInFullCardID := uuid.New()
	payoffCatID := uuid.New()
	day := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	bankOutflow := TransferCandidateRecord{
		ID:              uuid.New(),
		AccountID:       checkingID,
		AccountType:     "checking",
		Amount:          decimal.RequireFromString("-200.00"),
		TransactionDate: day,
	}
	debtCardInflow := TransferCandidateRecord{
		ID:                   uuid.New(),
		AccountID:            debtCardID,
		AccountType:          "credit_card",
		CardMode:             "DEBT_PAYDOWN",
		DebtPayoffCategoryID: &payoffCatID,
		Amount:               decimal.RequireFromString("200.00"),
		TransactionDate:      day,
	}

	t.Run("checking outflow + DEBT_PAYDOWN card inflow is a debt payment", func(t *testing.T) {
		if !isNonCardOutflow(bankOutflow) {
			t.Fatalf("expected checking -$200 to be a non-card outflow")
		}
		if !isDebtPaydownCardDeposit(debtCardInflow) {
			t.Fatalf("expected DEBT_PAYDOWN card +$200 with payoff category to be a debt-card deposit")
		}
		if !isDebtPaydownPaymentPair(bankOutflow, debtCardInflow) {
			t.Fatalf("expected checking->DEBT_PAYDOWN card pair to be a debt payment")
		}
	})

	t.Run("savings outflow + DEBT_PAYDOWN card inflow is a debt payment", func(t *testing.T) {
		savingsOut := bankOutflow
		savingsOut.AccountID = savingsID
		savingsOut.AccountType = "savings"
		if !isDebtPaydownPaymentPair(savingsOut, debtCardInflow) {
			t.Fatalf("expected savings->DEBT_PAYDOWN card pair to be a debt payment")
		}
	})

	t.Run("PAY_IN_FULL card inflow is not a debt payment", func(t *testing.T) {
		payInFullInflow := debtCardInflow
		payInFullInflow.AccountID = payInFullCardID
		payInFullInflow.CardMode = "PAY_IN_FULL"
		if isDebtPaydownCardDeposit(payInFullInflow) {
			t.Fatalf("PAY_IN_FULL card inflow must not be a debt-card deposit")
		}
		if isDebtPaydownPaymentPair(bankOutflow, payInFullInflow) {
			t.Fatalf("checking->PAY_IN_FULL card pair must stay an ordinary transfer")
		}
	})

	t.Run("DEBT_PAYDOWN card inflow without payoff category is not a debt payment", func(t *testing.T) {
		noCat := debtCardInflow
		noCat.DebtPayoffCategoryID = nil
		if isDebtPaydownCardDeposit(noCat) {
			t.Fatalf("DEBT_PAYDOWN inflow without payoff category must not be a debt-card deposit")
		}
		if isDebtPaydownPaymentPair(bankOutflow, noCat) {
			t.Fatalf("pair with category-less DEBT_PAYDOWN inflow must not be a debt payment")
		}
	})

	t.Run("credit-card outflow is not a non-card outflow", func(t *testing.T) {
		cardOut := TransferCandidateRecord{
			ID:          uuid.New(),
			AccountID:   payInFullCardID,
			AccountType: "credit_card",
			Amount:      decimal.RequireFromString("-50.00"),
		}
		if isNonCardOutflow(cardOut) {
			t.Fatalf("credit-card outflow must not be a non-card outflow")
		}
		if isDebtPaydownPaymentPair(cardOut, debtCardInflow) {
			t.Fatalf("card->card pair must not be a debt payment")
		}
	})

	t.Run("negative amount on DEBT_PAYDOWN card is not a deposit", func(t *testing.T) {
		neg := debtCardInflow
		neg.Amount = decimal.RequireFromString("-200.00")
		if isDebtPaydownCardDeposit(neg) {
			t.Fatalf("negative amount must not be a debt-card deposit")
		}
	})

	// Note: loan accounts are off-budget (is_on_budget = FALSE) and are filtered out of the
	// transfer-candidate query upstream, so a loan outflow never reaches pair detection.
	// isNonCardOutflow therefore only needs to exclude credit-card accounts.

	t.Run("paired checking/debt-card records are detected as a pair end to end", func(t *testing.T) {
		pairs, _ := FindTransferAndPassThroughMatches([]TransferCandidateRecord{bankOutflow, debtCardInflow})
		if len(pairs) != 1 {
			t.Fatalf("expected 1 pair, got %d", len(pairs))
		}
		out, in := bankOutflow, debtCardInflow
		if pairs[0].OutflowID != out.ID || pairs[0].InflowID != in.ID {
			t.Fatalf("unexpected pair orientation: %+v", pairs[0])
		}
		if !isDebtPaydownPaymentPair(out, in) {
			t.Fatalf("detected pair should be classified as a debt payment")
		}
	})
}

func TestSameAccountBookkeepingOffsets(t *testing.T) {
	cardID := uuid.New()
	day := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)

	t.Run("links same-account Offer promo APR expiration pair within 1 day", func(t *testing.T) {
		creditID := uuid.New()
		debitID := uuid.New()
		pairs, passThroughs := FindTransferAndPassThroughMatches([]TransferCandidateRecord{
			{
				ID:              creditID,
				AccountID:       cardID,
				AccountName:     "Chase Sapphire",
				Amount:          decimal.RequireFromString("30.81"),
				MerchantRaw:     "Offer 04 Promotional Apr Ended 12/11/26",
				TransactionDate: day,
			},
			{
				ID:              debitID,
				AccountID:       cardID,
				AccountName:     "Chase Sapphire",
				Amount:          decimal.RequireFromString("-30.81"),
				MerchantRaw:     "Offer 04 Moved To Standard Purch",
				TransactionDate: day,
			},
		})
		if len(pairs) != 1 || len(passThroughs) != 0 {
			t.Fatalf("expected 1 pair and 0 passThroughs, got pairs=%d passThroughs=%d", len(pairs), len(passThroughs))
		}
		if pairs[0].OutflowID != debitID || pairs[0].InflowID != creditID {
			t.Fatalf("unexpected pair: %+v", pairs[0])
		}
	})

	t.Run("does not link same-day merchant purchase and refund on same account", func(t *testing.T) {
		pairs, passThroughs := FindTransferAndPassThroughMatches([]TransferCandidateRecord{
			{
				ID:              uuid.New(),
				AccountID:       cardID,
				AccountName:     "Chase Sapphire",
				Amount:          decimal.RequireFromString("-42.50"),
				MerchantRaw:     "AMAZON.COM*1234",
				TransactionDate: day,
			},
			{
				ID:              uuid.New(),
				AccountID:       cardID,
				AccountName:     "Chase Sapphire",
				Amount:          decimal.RequireFromString("42.50"),
				MerchantRaw:     "AMAZON.COM*1234 REFUND",
				TransactionDate: day,
			},
		})
		if len(pairs) != 0 || len(passThroughs) != 0 {
			t.Fatalf("expected 0 matches for merchant purchase/refund, got pairs=%d passThroughs=%d", len(pairs), len(passThroughs))
		}
	})

	t.Run("does not link same-account bookkeeping entries more than 1 day apart", func(t *testing.T) {
		pairs, _ := FindTransferAndPassThroughMatches([]TransferCandidateRecord{
			{
				ID:              uuid.New(),
				AccountID:       cardID,
				AccountName:     "Chase Sapphire",
				Amount:          decimal.RequireFromString("9.99"),
				MerchantRaw:     "Offer 04 Promotional Apr Ended 12/11/26",
				TransactionDate: day,
			},
			{
				ID:              uuid.New(),
				AccountID:       cardID,
				AccountName:     "Chase Sapphire",
				Amount:          decimal.RequireFromString("-9.99"),
				MerchantRaw:     "Offer 04 Moved To Standard Purch",
				TransactionDate: day.AddDate(0, 0, 2),
			},
		})
		if len(pairs) != 0 {
			t.Fatalf("expected 0 pairs beyond 1 day, got %d", len(pairs))
		}
	})
}
