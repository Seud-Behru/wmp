package imports

import (
	"context"
	"time"

	"wmp/internal/audit"
)

type Service struct {
	store Store
	audit audit.Recorder
	nowFn func() time.Time
}

func NewService(store Store, aud audit.Recorder) *Service {
	return &Service{
		store: store,
		audit: aud,
		nowFn: func() time.Time { return time.Now().UTC() },
	}
}

func (s *Service) UploadAndDryRun(ctx context.Context, orgID, actorID, filename string, fileBytes []byte, mapping map[string]string, meta RequestMeta) (*ImportBatch, error) {
	parsed, report, shaHex, err := ParseWorkbook(filename, fileBytes, mapping)
	if err != nil {
		return nil, err
	}
	batch, err := s.store.CreateDryRunBatch(ctx, orgID, actorID, filename, shaHex, mapping, parsed, report, s.nowFn())
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, orgID, actorID, meta, "imports.dry_run_created", batch.ID, nil, map[string]any{
		"filename":  filename,
		"sha256":    shaHex,
		"valid":     report.Valid,
		"rowCounts": report.RowCounts,
	})
	return batch, nil
}

func (s *Service) GetBatch(ctx context.Context, orgID, batchID string) (*ImportBatch, error) {
	return s.store.GetBatch(ctx, orgID, batchID)
}

func (s *Service) Commit(ctx context.Context, orgID, actorID, batchID string, meta RequestMeta) (*ImportBatch, error) {
	batch, err := s.store.CommitBatch(ctx, orgID, actorID, batchID, s.nowFn())
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, orgID, actorID, meta, "imports.committed", batch.ID, nil, batch.ReconciliationReport)
	return batch, nil
}

func (s *Service) Rollback(ctx context.Context, orgID, actorID, batchID string, meta RequestMeta) (*ImportBatch, error) {
	batch, err := s.store.RollbackBatch(ctx, orgID, actorID, batchID, s.nowFn())
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, orgID, actorID, meta, "imports.rolled_back", batch.ID, nil, map[string]any{"status": batch.Status})
	return batch, nil
}

func (s *Service) recordAudit(ctx context.Context, orgID, userID string, meta RequestMeta, action, entityID string, before, after any) {
	if s.audit == nil {
		return
	}
	_ = s.audit.Record(ctx, audit.Entry{
		OrgID: &orgID, UserID: &userID, Channel: "web",
		Action: action, Entity: "import_batch", EntityID: &entityID,
		Before: before, After: after, IP: meta.IP, RequestID: meta.RequestID,
	})
}
