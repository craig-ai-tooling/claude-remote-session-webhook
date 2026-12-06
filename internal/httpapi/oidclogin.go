package httpapi

// oidclogin.go is the two routes that turn a sign-in at an OpenID Connect
// provider into the cookie oidcdoor.go verifies (spec 021,
// contracts/oidc-routes.md). Like login.go's they stand in front of layer 1,
// are registered only for the door that was built, and answer every refusal
// with the browser door's one uniform 401.

import (
	"crypto/subtle"
	"errors"
	"net/http"

	"github.com/nctiggy/claude-remote-session-webhook/internal/access"
	"github.com/nctiggy/claude-remote-session-webhook/internal/auth"
	"github.com/nctiggy/claude-remote-session-webhook/internal/config"
)

const (
	pathOIDCStart       = "/login/oidc"
	patternOIDCStart    = http.MethodPost + " " + pathOIDCStart
	patternOIDCCallback = http.MethodGet + " " + config.OIDCCallbackPath
	pageOIDCContinue    = "oidc-continue"
)

// oidcContinueView is what the forwarding page renders: where to send the
// browser, and the provider's name for the link.
type oidcContinueView struct {
	To   string
	Name string
}

// The refusals, for the trail and never for a caller.
var (
	errOIDCStartCrossSite      = errors.New("the provider sign-in was started from another site")
	errOIDCProviderUnavailable = errors.New("the identity provider's metadata was not available")
	errOIDCProviderRefused     = errors.New("the identity provider answered the sign-in with an error")
	errOIDCStateMismatch       = errors.New("the callback's state is not this attempt's")
	errOIDCExchangeFailed      = errors.New("the authorization code was not exchanged for an ID token")
	errOIDCTokenRefused        = errors.New("the ID token did not verify")
	errOIDCMethodMissing       = errors.New("the sign-in did not use a required authentication method")
	errOIDCNotAllowlisted      = errors.New("neither the subject nor a verified email is allowlisted")
)

// The two reasons on an allowed callback. Which list matched, never the entry.
const (
	reasonOIDCBySubject = "admitted by subject"
	reasonOIDCByEmail   = "admitted by email"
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
		// A page rather than a 303: form-action 'self' stops a redirect that
		// follows a form submission to another origin (oidc-continue.html).
		s.renderPage(w, r, http.StatusOK, pageOIDCContinue, oidcContinueView{To: to, Name: door.name})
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

// oidcCallback receives the provider's redirect: the sign-in cookie and the
// fleet on success, the uniform refusal on anything else. crossSite is not asked
// here, because that redirect is a cross-site navigation by nature; the attempt
// cookie, state, PKCE and nonce are what bind it.
func (s *Server) oidcCallback(door *oidcDoor) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		how, err := s.admitOIDCCallback(w, r, door)
		if err != nil {
			AuditFrom(r.Context()).Deny(err.Error())
			s.refuseBrowser(w)
			return
		}
		if ra := AuditFrom(r.Context()); ra != nil {
			ra.allow(string(auth.CallerOperator))
			ra.rec.Reason = how
		}
		http.Redirect(w, r, pathFleet, http.StatusSeeOther)
	}
}

// admitOIDCCallback runs the contract's steps in the contract's order and says
// how the person was admitted. Its errors are sentinels alone: everything it
// reads is the caller's or the provider's text.
func (s *Server) admitOIDCCallback(w http.ResponseWriter, r *http.Request, door *oidcDoor) (string, error) {
	if !s.logins.allow(sourceOf(r)) {
		return "", errLoginRateExceeded
	}
	query := r.URL.Query()
	if query.Has("error") {
		return "", errOIDCProviderRefused
	}
	attempt, err := door.readAttempt(r)
	if err != nil {
		return "", err
	}
	// State before consuming, so that a callback this browser did not start
	// cannot spend the attempt it is waiting on.
	if subtle.ConstantTimeCompare([]byte(query.Get("state")), []byte(attempt.state)) != 1 {
		return "", errOIDCStateMismatch
	}
	if err := door.consume(attempt.state, attempt.expiry); err != nil {
		return "", err
	}
	door.clearAttempt(w, r)

	raw, err := door.provider.Exchange(r.Context(), query.Get("code"), attempt.verifier)
	if err != nil {
		return "", errOIDCExchangeFailed
	}
	identity, err := door.provider.VerifyIDToken(raw, attempt.nonce)
	switch {
	case errors.Is(err, access.ErrOIDCMethod):
		return "", errOIDCMethodMissing
	case err != nil:
		return "", errOIDCTokenRefused
	}
	how, ok := door.allowlisted(identity)
	if !ok {
		return "", errOIDCNotAllowlisted
	}
	// Last, so that no sign-in leaves beside a refusal.
	if err := door.issue(w, r, identity.Subject, identity.SessionExpiry); err != nil {
		return "", err
	}
	return how, nil
}
