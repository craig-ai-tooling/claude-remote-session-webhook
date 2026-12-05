package httpapi

// oidclogin.go is the two routes that turn a sign-in at an OpenID Connect
// provider into the cookie oidcdoor.go verifies (spec 021,
// contracts/oidc-routes.md). Like login.go's they stand in front of layer 1,
// are registered only for the door that was built, and answer every refusal
// with the browser door's one uniform 401.

import (
	"errors"
	"net/http"

	"github.com/nctiggy/claude-remote-session-webhook/internal/config"
)

const (
	pathOIDCStart       = "/login/oidc"
	patternOIDCStart    = http.MethodPost + " " + pathOIDCStart
	patternOIDCCallback = http.MethodGet + " " + config.OIDCCallbackPath
)

// The refusals, for the trail and never for a caller.
var (
	errOIDCStartCrossSite      = errors.New("the provider sign-in was started from another site")
	errOIDCProviderUnavailable = errors.New("the identity provider's metadata was not available")
	errOIDCCallbackUnfinished  = errors.New("the provider sign-in cannot be completed yet")
)

// oidcStart sends the browser to the provider with an attempt bound to it.
func (s *Server) oidcStart(door *oidcDoor) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		to, err := s.admitOIDCStart(w, r, door)
		if err != nil {
			AuditFrom(r.Context()).Deny(err.Error())
			s.refuseBrowser(w)
			return
		}
		// No caller: nobody has proved anything yet.
		AuditFrom(r.Context()).allow("")
		http.Redirect(w, r, to, http.StatusSeeOther)
	}
}

// admitOIDCStart answers where to send the browser, in admitLogin's order and
// for its reasons: cross-site first, so that a hostile page cannot spend the
// budget, and the budget before anything calls the provider.
func (s *Server) admitOIDCStart(w http.ResponseWriter, r *http.Request, door *oidcDoor) (string, error) {
	if crossSite(r) {
		return "", errOIDCStartCrossSite
	}
	if !s.logins.allow(sourceOf(r)) {
		return "", errLoginRateExceeded
	}
	a, err := door.newAttempt()
	if err != nil {
		return "", err
	}
	// The provider's metadata is fetched here, on the first use. The error is
	// replaced so the record carries one authored sentence.
	to, err := door.provider.AuthorizeURL(a.state, a.nonce, a.challenge())
	if err != nil {
		return "", errOIDCProviderUnavailable
	}
	if door.consumedFull() {
		return "", errOIDCStatesFull
	}
	// Last, so that no cookie leaves beside a refusal.
	if err := door.issueAttempt(w, r, a); err != nil {
		return "", err
	}
	return to, nil
}

// oidcCallback refuses everybody until the checks that admit somebody exist.
func (s *Server) oidcCallback() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		AuditFrom(r.Context()).Deny(errOIDCCallbackUnfinished.Error())
		s.refuseBrowser(w)
	}
}
