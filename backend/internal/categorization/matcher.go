package categorization

import (
	"regexp"
	"strings"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

type MatchableTx struct {
	MerchantRaw   string
	MerchantClean *string
	MerchantMCC   *string
	AccountID     uuid.UUID
	Amount        decimal.Decimal
}

var mccCodePattern = regexp.MustCompile(`^\d{4}$`)

// NormalizeMCCCodes parses a comma- or whitespace-separated list of 4-digit MCC codes
// into a deduplicated comma-separated string. Returns nil when empty.
func NormalizeMCCCodes(raw *string) (*string, error) {
	if raw == nil {
		return nil, nil
	}
	trimmed := strings.TrimSpace(*raw)
	if trimmed == "" {
		return nil, nil
	}
	fields := strings.FieldsFunc(trimmed, func(r rune) bool {
		return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n' || r == '\r'
	})
	if len(fields) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{}, len(fields))
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		code := strings.TrimSpace(f)
		if code == "" {
			continue
		}
		if !mccCodePattern.MatchString(code) {
			return nil, ErrInvalidRule
		}
		if _, dup := seen[code]; dup {
			continue
		}
		seen[code] = struct{}{}
		out = append(out, code)
	}
	if len(out) == 0 {
		return nil, nil
	}
	joined := strings.Join(out, ",")
	return &joined, nil
}

// MCCMatches checks whether a transaction's 4-digit MCC matches any code in a rule's MCC filter.
// An empty/nil rule filter always matches.
func MCCMatches(ruleMCCCodes *string, txMCC *string) bool {
	if ruleMCCCodes == nil || strings.TrimSpace(*ruleMCCCodes) == "" {
		return true
	}
	if txMCC == nil {
		return false
	}
	code := strings.TrimSpace(*txMCC)
	if code == "" {
		return false
	}
	for _, part := range strings.Split(*ruleMCCCodes, ",") {
		if strings.TrimSpace(part) == code {
			return true
		}
	}
	return false
}

func normalizeMatchText(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(s)), " ")
}

// PatternMatches checks whether pattern matches either merchant_clean or merchant_raw case-insensitively.
func PatternMatches(matchType, pattern, merchantRaw string, merchantClean *string) bool {
	mt := strings.ToUpper(strings.TrimSpace(matchType))
	if mt == "" {
		mt = MatchTypeContains
	}

	rawPat := strings.TrimSpace(pattern)
	if rawPat == "" {
		return false
	}

	if mt == MatchTypeRegex {
		re, err := regexp.Compile("(?i)" + rawPat)
		if err != nil {
			return false
		}
		if merchantClean != nil {
			if c := strings.TrimSpace(*merchantClean); c != "" && re.MatchString(c) {
				return true
			}
		}
		if r := strings.TrimSpace(merchantRaw); r != "" && re.MatchString(r) {
			return true
		}
		return false
	}

	pat := normalizeMatchText(rawPat)
	if pat == "" {
		return false
	}

	var candidates [2]string
	n := 0
	if merchantClean != nil {
		if c := normalizeMatchText(*merchantClean); c != "" {
			candidates[n] = c
			n++
		}
	}
	if r := normalizeMatchText(merchantRaw); r != "" {
		candidates[n] = r
		n++
	}

	for i := 0; i < n; i++ {
		switch mt {
		case MatchTypeExact:
			if candidates[i] == pat {
				return true
			}
		case MatchTypeStartsWith:
			if strings.HasPrefix(candidates[i], pat) {
				return true
			}
		case MatchTypeEndsWith:
			if strings.HasSuffix(candidates[i], pat) {
				return true
			}
		case MatchTypeContains:
			if strings.Contains(candidates[i], pat) {
				return true
			}
		}
	}
	return false
}

// DirectionMatches validates whether txAmount matches EXPENSE, INFLOW, or ANY.
func DirectionMatches(direction string, txAmount decimal.Decimal) bool {
	switch strings.ToUpper(strings.TrimSpace(direction)) {
	case "", DirectionAny:
		return true
	case DirectionExpense:
		return txAmount.Sign() < 0
	case DirectionInflow:
		return txAmount.Sign() > 0
	default:
		return false
	}
}

// RuleMatches evaluates whether an active rule matches the given transaction attributes.
func RuleMatches(rule Rule, tx MatchableTx) bool {
	if !rule.IsActive {
		return false
	}
	if rule.AccountID != nil && *rule.AccountID != uuid.Nil && tx.AccountID != *rule.AccountID {
		return false
	}
	if !DirectionMatches(rule.Direction, tx.Amount) {
		return false
	}

	absAmt := tx.Amount.Abs()
	if rule.MinAmount != nil && absAmt.LessThan(rule.MinAmount.Abs()) {
		return false
	}
	if rule.MaxAmount != nil && absAmt.GreaterThan(rule.MaxAmount.Abs()) {
		return false
	}

	hasPattern := strings.TrimSpace(rule.MerchantPattern) != ""
	hasMCC := rule.MCCCodes != nil && strings.TrimSpace(*rule.MCCCodes) != ""
	if !hasPattern && !hasMCC {
		return false
	}
	if hasPattern && !PatternMatches(rule.MatchType, rule.MerchantPattern, tx.MerchantRaw, tx.MerchantClean) {
		return false
	}
	if hasMCC && !MCCMatches(rule.MCCCodes, tx.MerchantMCC) {
		return false
	}
	return true
}
