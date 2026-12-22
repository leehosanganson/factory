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

// ReadsThreadJob grants the creator every run and the current owner only their own.
func ReadsThreadJob(principal, creator, owner, startedBy string) bool {
	return HoldsThread(principal, creator, owner) && (principal == creator || principal == startedBy)
}

// readsJobSQL mirrors ReadsThreadJob for j, falling back to the submitter only for standalone Jobs.
func readsJobSQL(p string) string {
	return `COALESCE((SELECT t.submitter=` + p + ` OR (COALESCE(t.owner,'')=` + p + ` AND j.submitter=` + p + `)
 FROM factory_thread_jobs m JOIN factory_threads t ON t.id=m.thread_id WHERE m.job_id=j.id), j.submitter=` + p + `)`
}
