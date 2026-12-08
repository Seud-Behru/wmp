package dashboards

import (
	"context"
	"math"
	"sort"
	"time"

	"wmp/internal/rbac"
)

type Service struct {
	store Store
	rbac  *rbac.Service
	nowFn func() time.Time
	loc   *time.Location
}

func NewService(store Store, rbacSvc *rbac.Service) *Service {
	loc, err := time.LoadLocation("Africa/Addis_Ababa")
	if err != nil {
		loc = time.FixedZone("EAT", 3*3600)
	}
	return &Service{
		store: store,
		rbac:  rbacSvc,
		nowFn: func() time.Time { return time.Now().UTC() },
		loc:   loc,
	}
}

func (s *Service) SetClock(fn func() time.Time) {
	s.nowFn = fn
}

func (s *Service) GetMyDashboard(ctx context.Context, orgID, userID string) (*PersonalDashboard, error) {
	localNow := s.nowFn().In(s.loc)
	todayStr := localNow.Format("2006-01-02")
	soonEndStr := localNow.AddDate(0, 0, 2).Format("2006-01-02")
	return s.store.GetPersonalDashboardData(ctx, orgID, userID, todayStr, soonEndStr)
}

func (s *Service) GetProjectDashboard(ctx context.Context, orgID, viewerID, projectID string) (*ProjectKPIs, error) {
	canReadAll := false
	if s.rbac != nil {
		var err error
		canReadAll, err = s.rbac.Can(ctx, viewerID, "read", "projects", rbac.Scope{OrgID: orgID, Type: rbac.ScopeOrganization})
		if err != nil {
			return nil, err
		}
	}
	ok, err := s.store.CanAccessProjectDashboard(ctx, orgID, viewerID, projectID, canReadAll)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrForbidden
	}
	kpis, _, err := s.store.GetProjectKPIs(ctx, orgID, projectID)
	return kpis, err
}

// ComputeRatioPercent calculates rounded percentage [0..100] safely when denominator == 0.
func ComputeRatioPercent(num, den int) float64 {
	if den <= 0 || num <= 0 {
		return 0
	}
	return math.Round((float64(num)/float64(den))*10000) / 100
}

// ComputeMedianCycleDays computes median completion cycle days per SRS Section 9 (FR-DSH-04).
func ComputeMedianCycleDays(days []float64) float64 {
	if len(days) == 0 {
		return 0
	}
	cp := make([]float64, len(days))
	copy(cp, days)
	sort.Float64s(cp)
	mid := len(cp) / 2
	var med float64
	if len(cp)%2 == 1 {
		med = cp[mid]
	} else {
		med = (cp[mid-1] + cp[mid]) / 2.0
	}
	return math.Round(med*100) / 100
}
