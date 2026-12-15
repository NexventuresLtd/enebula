package admin

// CSVText exposes the formula guard to the tests.
func CSVText(s string) string { return csvText(s) }

// FailAfterAudit makes every audit write fail the transaction afterwards, to
// prove the audit row and the change commit or roll back together.
func FailAfterAudit(s *Service, f func(action string) error) { s.afterAudit = f }

// Redact exposes the phone filter for staff free text.
func Redact(s string) string { return redact(s) }

// SetRowCaps lowers the row caps of a CSV export and of each reconciliation
// check.
func SetRowCaps(s *Service, csv, reconcile int) { s.csvMaxRows, s.reconcileCap = csv, reconcile }
