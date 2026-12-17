package repository

import "time"

// EvalLabAuditWindow uses JST calendar dates. Until is exclusive and AsOf bounds
// observations; it does not turn mutable rows into historical snapshots.
type EvalLabAuditWindow struct {
	From, Until, AsOf time.Time
}
