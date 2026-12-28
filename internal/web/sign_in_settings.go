package restweb

import (
	"net/http"
	"time"
)

func (h *Handler) teamSignInSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPut {
		var input struct {
			Join  string  `json:"join"`
			Group *string `json:"group"`
		}
		if !decodeAccountBody(w, r, &input) {
			return
		}
		if input.Group == nil {
			writeAccountError(w, 400, "invalid_policy", "Set a group or leave it empty.")
			return
		}
		if err := h.accounts.SetSignInPolicy(input.Join, *input.Group); err != nil {
			writeAccountFailure(w, err)
			return
		}
	}
	join, group, err := h.accounts.SignInPolicy()
	if err != nil {
		writeAccountFailure(w, err)
		return
	}
	type service struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		On   bool   `json:"on"`
	}
	services := []service{{googleProvider, "Google", h.signInProvider(googleProvider) != nil}, {githubProvider, "GitHub", h.signInProvider(githubProvider) != nil}, {teamProvider, "Team", false}}
	status := map[string]string{"issuer": "", "client_id": "", "state": "off", "checked_at": ""}
	if p := h.signInProvider(teamProvider); p != nil {
		c := p.team.config
		services[2] = service{teamProvider, c.Name, true}
		_, state, checked := p.team.discover(r.Context(), r.URL.Path == testSignInPath)
		status = map[string]string{"issuer": c.Issuer, "client_id": c.ClientID, "state": state, "checked_at": checked.Format(time.RFC3339)}
	}
	writeJSON(w, http.StatusOK, map[string]any{"services": services, "oidc": status, "join": join, "group": group})
}
