package restjobs

// threadOwnerMayChange reports whether actorID may change a Thread's owner: its
// submitter, its current owner, or an operator. The owner is a label only, so
// this check grants no other control.
func threadOwnerMayChange(actorID string, operator bool, submitter, owner string) bool {
	return operator || actorID == submitter || actorID == owner
}
