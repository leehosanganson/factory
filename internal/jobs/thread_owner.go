package restjobs

// threadOwnerMayChange reports whether actorID may change a Thread's owner: its
// submitter, its current owner, or an operator. The owner is a label only, so
// this check grants no other control.
func threadOwnerMayChange(actorID string, operator bool, submitter, owner string) bool {
	return operator || actorID == submitter || actorID == owner
}

// completionRule reports whether actorID may complete a Thread with the given
// submitter and owner.
type completionRule func(actorID, submitter, owner string) bool

// completedBySubmitter lets only the submitter complete a Thread.
func completedBySubmitter(actorID, submitter, _ string) bool { return actorID == submitter }

// completedByApprover lets whoever may approve a merge complete the Thread: its
// submitter, its current owner, or an operator.
func completedByApprover(operator bool) completionRule {
	return func(actorID, submitter, owner string) bool {
		return threadOwnerMayChange(actorID, operator, submitter, owner)
	}
}
