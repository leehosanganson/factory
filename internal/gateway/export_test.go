package gateway

// HeldKeys counts the per-grant and fallback keys the gateway's live grants
// hold, so tests can see keys dropped on revoke and expiry.
func HeldKeys(gw *Gateway) int {
	gw.mu.Lock()
	defer gw.mu.Unlock()
	n := 0
	for _, entry := range gw.grants {
		n += len(entry.keys)
	}
	return n
}
