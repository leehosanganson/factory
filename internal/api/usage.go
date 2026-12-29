package restapi

import (
	"context"
	"net/http"
	"time"
)

func (h *Handler) getUsage(c routeCall) {
	q := c.r.URL.Query()
	from, e1 := time.Parse(time.RFC3339, q.Get("from"))
	to, e2 := time.Parse(time.RFC3339, q.Get("to"))
	if e1 != nil || e2 != nil || !from.Before(to) || to.Sub(from) > 366*24*time.Hour || len(q) != 2 || len(q["from"]) != 1 || len(q["to"]) != 1 {
		writeError(c.w, http.StatusBadRequest, "invalid_request", "Give a start and end time up to 366 days apart.")
		return
	}
	ctx, cancel := context.WithTimeout(c.r.Context(), 5*time.Second)
	defer cancel()
	totals, err := h.viewer(c.r, c.caller).Usage(ctx, from, to)
	if err != nil {
		h.writeManagerError(c.w, err)
		return
	}
	writeJSON(c.w, http.StatusOK, totals)
}
