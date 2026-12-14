package admin

// CSVText exposes the formula guard to the tests.
func CSVText(s string) string { return csvText(s) }

// FailAfterAudit makes every audit write fail the transaction afterwards, to
// prove the audit row and the change commit or roll back together.
func FailAfterAudit(s *Service, f func(action string) error) { s.afterAudit = f }
