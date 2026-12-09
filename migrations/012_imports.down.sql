DROP TABLE IF EXISTS assessment_scores;
DROP TABLE IF EXISTS assessment_participants;
DROP TABLE IF EXISTS assessments;
DROP TABLE IF EXISTS assessment_templates;
DROP TABLE IF EXISTS import_idempotency_keys;
DROP TABLE IF EXISTS import_batches;

DELETE FROM role_permissions
WHERE permission_id IN (SELECT id FROM permissions WHERE resource = 'imports');
DELETE FROM permissions WHERE resource = 'imports';
