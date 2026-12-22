package restjobs

// HoldsThread reports whether a Thread is principalID's: they created it, or it is assigned to them now.
// It decides who may list, read and run it. Being assigned gives that Thread only, and ends with the
// assignment. holdsThreadSQL is the same rule for the stores.
func HoldsThread(principalID, submitter, owner string) bool {
	return principalID != "" && (principalID == submitter || principalID == owner)
}

// holdsThreadSQL is HoldsThread for one factory_threads row. table names the row and placeholder the principal.
func holdsThreadSQL(table, placeholder string) string {
	return placeholder + ` IN (` + table + `.submitter,` + table + `.owner)`
}

// threadOwnerMayChange reports whether actorID may change or complete a Thread:
// whoever holds it, or an operator.
func threadOwnerMayChange(actorID string, operator bool, submitter, owner string) bool {
	return operator || HoldsThread(actorID, submitter, owner)
}

// readsJobSQL is the rule of GetForPrincipal for the factory_jobs row j: its submitter, or the creator of
// its Thread. Each use of placeholder is the principal.
func readsJobSQL(placeholder string) string {
	return `(j.submitter=` + placeholder + ` OR EXISTS(SELECT 1 FROM factory_thread_jobs m JOIN factory_threads t ON t.id=m.thread_id WHERE m.job_id=j.id AND t.submitter=` + placeholder + `))`
}
