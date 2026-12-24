package ai

import (
	"context"
	"errors"
)

var (
	ErrDailyLimitExceeded    = errors.New("per-user daily AI request limit exceeded")
	ErrMonthlyBudgetExceeded = errors.New("organization monthly AI token budget exceeded")
)

// UsageReader reads current daily request and monthly token usage.
type UsageReader interface {
	UsageSummary(ctx context.Context, orgID, userID string) (dailyRequests int, monthlyTokens int64, err error)
}

// CheckBudget verifies that the user's daily request cap and org's monthly token cap are not exceeded.
func CheckBudget(ctx context.Context, reader UsageReader, orgID, userID string, settings Settings) error {
	if reader == nil {
		return nil
	}
	daily, monthly, err := reader.UsageSummary(ctx, orgID, userID)
	if err != nil {
		return err
	}
	if settings.PerUserDailyRequests > 0 && daily >= settings.PerUserDailyRequests {
		return ErrDailyLimitExceeded
	}
	if settings.MonthlyTokenBudget > 0 && monthly >= settings.MonthlyTokenBudget {
		return ErrMonthlyBudgetExceeded
	}
	return nil
}
