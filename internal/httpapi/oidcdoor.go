package httpapi

// oidcdoor.go is layer 1 for a daemon that signs its operator in through an
// OpenID Connect provider (spec 021). It holds the two cookies that door issues:
// the short-lived one binding a sign-in attempt to the browser that started it,
// and the sign-in itself.
//
// Both are stateless in the password door's sense: verified by recomputing, never
// by looking up. The one thing remembered is which attempts have been spent,
// because single use cannot be recomputed.

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nctiggy/claude-remote-session-webhook/internal/access"
	"github.com/nctiggy/claude-remote-session-webhook/internal/auth"
	"github.com/nctiggy/claude-remote-session-webhook/internal/config"
)

const (
	// cookieOIDCSignIn is apart from cookieDashboardSession so that neither
	// door's MAC ever has to cover the other's fields (research R7).
	cookieOIDCSignIn  = "crsw_dashboard_oidc"
	cookieOIDCAttempt = "crsw_oidc_attempt"

	// oidcAttemptPath keeps the attempt cookie off every route but the two that
	// are part of signing in.
	oidcAttemptPath     = "/login/oidc"
	oidcAttemptLifetime = 10 * time.Minute

	// oidcSignInCeiling bounds a sign-in whatever the configuration says.
	oidcSignInCeiling = 24 * time.Hour

	// maxConsumedStates bounds the one map this door keeps.
	maxConsumedStates = 1024

	oidcAttemptLabel = "crswd oidc attempt v1"
	oidcSignInLabel  = "crswd oidc session v1"

	// oidcOperator is a constant for passwordOperator's reasons. The provider's
	// own claims about who this is are text it authored and are carried nowhere.
	oidcOperator = "operator (oidc)"

	// One random value, and the attempt cookie's payload: state, nonce and
	// verifier, then the expiry as eight bytes.
	oidcRandomLen  = 32
	oidcAttemptLen = 3*oidcRandomLen + 8
)

// The refusals, for the trail and never for a caller.
var (
	errOIDCDoorUnkeyed      = errors.New("the OIDC door was built without a signing key")
	errOIDCDoorUnconfigured = errors.New("the OIDC door was built without an issuer and a session maximum")
	errOIDCRandom           = errors.New("no random bytes could be read for a sign-in attempt")
	errOIDCUnsignable       = errors.New("an OIDC cookie's MAC could not be computed")

	errOIDCAttemptMissing   = errors.New("the request carried no sign-in attempt cookie")
	errOIDCAttemptMalformed = errors.New("the sign-in attempt cookie is not a payload and a MAC")
	errOIDCAttemptMismatch  = errors.New("the sign-in attempt cookie does not verify")
	errOIDCAttemptExpired   = errors.New("the sign-in attempt has expired")
	errOIDCStateReplayed    = errors.New("the sign-in attempt was already used")
	errOIDCStatesFull       = errors.New("too many sign-in attempts are being remembered")

	errOIDCSignInMissing   = errors.New("the request carried no provider sign-in cookie")
	errOIDCSignInMalformed = errors.New("the provider sign-in cookie is not an expiry, a subject digest and a MAC")
	errOIDCSignInExpired   = errors.New("the provider sign-in has expired")
	errOIDCSignInMismatch  = errors.New("the provider sign-in cookie does not verify")
)

// oidcDoor is layer 1 when an OpenID Connect provider is configured.
type oidcDoor struct {
	// key is a copy of CRSW_SHARED_SECRET, so rotating it ends every sign-in.
	key []byte

	issuer     string
	sessionMax time.Duration

	// name labels the sign-in control and the forwarding page's link.
	name string

	// configDigest is inside both MACs, so editing any setting that decides who
	// gets in ends every outstanding sign-in (FR-015). That is also why the
	// allowlist is not re-read per request.
	configDigest string

	// provider is the one client of the configured issuer.
	provider *access.OIDCVerifier

	// subjects and emails are who may sign in. The emails arrive lower-cased
	// from config, as OIDCIdentity.Email does from access.
	subjects, emails []string

	clock clock

	// mu guards consumed: each spent state, kept until its attempt would have
	// expired anyway.
	mu       sync.Mutex
	consumed map[string]time.Time
}

// newOIDCDoor builds the door from a validated Config, refusing rather than
// defaulting anything whose absence would weaken it.
func newOIDCDoor(secret []byte, cfg *config.Config) (*oidcDoor, error) {
	switch {
	case len(secret) == 0:
		return nil, errOIDCDoorUnkeyed
	case cfg == nil || cfg.OIDCIssuer == "" || cfg.OIDCSessionMax <= 0:
		return nil, errOIDCDoorUnconfigured
	}
	digest, err := oidcConfigDigest(cfg)
	if err != nil {
		return nil, err
	}
	// Calls nobody: a provider that is down must not stop the daemon.
	provider, err := access.NewOIDC(access.OIDCConfig{
		Issuer:       cfg.OIDCIssuer,
		ClientID:     cfg.OIDCClientID,
		RedirectURL:  cfg.OIDCRedirectURL,
		ClientSecret: cfg.OIDCClientSecret,
		RequiredAMR:  cfg.OIDCRequiredAMR,
	})
	if err != nil {
		return nil, fmt.Errorf("build the OIDC provider client: %w", err)
	}
	return &oidcDoor{
		provider:     provider,
		subjects:     slices.Clone(cfg.OIDCAllowedSubjects),
		emails:       slices.Clone(cfg.OIDCAllowedEmails),
		key:          append([]byte(nil), secret...),
		issuer:       cfg.OIDCIssuer,
		name:         cfg.OIDCName,
		sessionMax:   cfg.OIDCSessionMax,
		configDigest: digest,
		clock:        systemClock{},
		consumed:     make(map[string]time.Time),
	}, nil
}

// allowlisted says which list admits a verified identity: the subject first,
// then the verified email (empty when the provider did not verify one).
func (d *oidcDoor) allowlisted(identity access.OIDCIdentity) (string, bool) {
	switch {
	case slices.Contains(d.subjects, identity.Subject):
		return reasonOIDCBySubject, true
	case identity.Email != "" && slices.Contains(d.emails, identity.Email):
		return reasonOIDCByEmail, true
	}
	return "", false
}

// oidcConfigDigest is JSON over a struct rather than joined strings, so that no
// value can be moved from one setting into its neighbour and digest the same.
// The lists are sorted: reordering one changes nobody's access.
func oidcConfigDigest(cfg *config.Config) (string, error) {
	sorted := func(list []string) []string {
		out := slices.Clone(list)
		slices.Sort(out)
		return out
	}
	encoded, err := json.Marshal(struct {
		Issuer, ClientID, RedirectURL string
		Subjects, Emails, AMR         []string
		SessionMax                    time.Duration
	}{
		cfg.OIDCIssuer, cfg.OIDCClientID, cfg.OIDCRedirectURL,
		sorted(cfg.OIDCAllowedSubjects), sorted(cfg.OIDCAllowedEmails), sorted(cfg.OIDCRequiredAMR),
		cfg.OIDCSessionMax,
	})
	if err != nil {
		return "", fmt.Errorf("digest the OIDC settings: %w", err)
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:]), nil
}

// mac is the one place either cookie's MAC exists. The label keeps the two, the
// password cookie and a request signature from ever verifying as each other.
func (d *oidcDoor) mac(label string, fields ...string) (string, error) {
	mac := hmac.New(sha256.New, d.key)
	payload := strings.Join(append([]string{label, d.configDigest}, fields...), dashboardSessionFieldSeparator)
	if _, err := io.WriteString(mac, payload); err != nil {
		return "", errOIDCUnsignable
	}
	return hex.EncodeToString(mac.Sum(nil)), nil
}

// oidcAttempt is one sign-in in progress. Its three values are base64url of 32
// random bytes each, the spelling they travel to the provider in.
type oidcAttempt struct {
	state, nonce, verifier string
	// expiry is whole seconds, which is all the cookie carries.
	expiry time.Time
}

func (d *oidcDoor) newAttempt() (oidcAttempt, error) {
	var raw [3 * oidcRandomLen]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return oidcAttempt{}, errOIDCRandom
	}
	return attemptFrom(raw[:], d.clock.Now().Add(oidcAttemptLifetime).Unix()), nil
}

func attemptFrom(raw []byte, expiry int64) oidcAttempt {
	enc := base64.RawURLEncoding
	return oidcAttempt{
		state:    enc.EncodeToString(raw[:oidcRandomLen]),
		nonce:    enc.EncodeToString(raw[oidcRandomLen : 2*oidcRandomLen]),
		verifier: enc.EncodeToString(raw[2*oidcRandomLen : 3*oidcRandomLen]),
		expiry:   time.Unix(expiry, 0),
	}
}

// challenge is PKCE S256 over the verifier.
func (a oidcAttempt) challenge() string {
	sum := sha256.Sum256([]byte(a.verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// issueAttempt binds an attempt to the browser that started it. SameSite=Lax so
// that it rides the provider's top-level redirect back.
func (d *oidcDoor) issueAttempt(w http.ResponseWriter, r *http.Request, a oidcAttempt) error {
	raw := make([]byte, 0, oidcAttemptLen)
	for _, part := range []string{a.state, a.nonce, a.verifier} {
		b, err := base64.RawURLEncoding.DecodeString(part)
		if err != nil || len(b) != oidcRandomLen {
			return errOIDCAttemptMalformed
		}
		raw = append(raw, b...)
	}
	raw = binary.BigEndian.AppendUint64(raw, uint64(a.expiry.Unix())) //nolint:gosec // G115: a time after 1970.
	payload := base64.RawURLEncoding.EncodeToString(raw)
	mac, err := d.mac(oidcAttemptLabel, payload)
	if err != nil {
		return err
	}
	setOIDCCookie(w, r, cookieOIDCAttempt, payload+dashboardSessionSeparator+mac,
		oidcAttemptPath, int(oidcAttemptLifetime/time.Second))
	return nil
}

// readAttempt answers the attempt this browser carries. Every cookie of the name
// is tried, for the reason passwordDoor.Verify tries them all.
func (d *oidcDoor) readAttempt(r *http.Request) (oidcAttempt, error) {
	refusal := errOIDCAttemptMissing
	for _, c := range r.CookiesNamed(cookieOIDCAttempt) {
		a, err := d.verifyAttempt(c.Value)
		if err != nil {
			refusal = err
			continue
		}
		return a, nil
	}
	return oidcAttempt{}, refusal
}

// verifyAttempt checks the MAC before decoding a byte of the payload.
func (d *oidcDoor) verifyAttempt(value string) (oidcAttempt, error) {
	payload, mac, ok := strings.Cut(value, dashboardSessionSeparator)
	if !ok || !isHexMAC(mac) {
		return oidcAttempt{}, errOIDCAttemptMalformed
	}
	want, err := d.mac(oidcAttemptLabel, payload)
	if err != nil {
		return oidcAttempt{}, err
	}
	if !hmac.Equal([]byte(want), []byte(mac)) {
		return oidcAttempt{}, errOIDCAttemptMismatch
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil || len(raw) != oidcAttemptLen {
		return oidcAttempt{}, errOIDCAttemptMalformed
	}
	a := attemptFrom(raw, int64(binary.BigEndian.Uint64(raw[3*oidcRandomLen:]))) //nolint:gosec // G115: covered by the MAC.
	if !d.clock.Now().Before(a.expiry) {
		return oidcAttempt{}, errOIDCAttemptExpired
	}
	return a, nil
}

func (d *oidcDoor) clearAttempt(w http.ResponseWriter, r *http.Request) {
	setOIDCCookie(w, r, cookieOIDCAttempt, "", oidcAttemptPath, -1)
}

// consume spends a state. It is one critical section, so of two callbacks
// carrying the same state exactly one gets nil.
func (d *oidcDoor) consume(state string, expiry time.Time) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	d.sweepLocked()
	if _, spent := d.consumed[state]; spent {
		return errOIDCStateReplayed
	}
	// Refused rather than evicting: forgetting a spent state would let it be
	// spent again.
	if len(d.consumed) >= maxConsumedStates {
		return errOIDCStatesFull
	}
	d.consumed[state] = expiry
	return nil
}

// consumedFull is what the start route asks, so that no attempt is issued that
// the callback would have no room to spend.
func (d *oidcDoor) consumedFull() bool {
	d.mu.Lock()
	defer d.mu.Unlock()

	d.sweepLocked()
	return len(d.consumed) >= maxConsumedStates
}

func (d *oidcDoor) sweepLocked() {
	now := d.clock.Now()
	for state, expiry := range d.consumed {
		if !now.Before(expiry) {
			delete(d.consumed, state)
		}
	}
}

// issue writes the sign-in cookie for a subject the callback admitted. It ends
// at the configured maximum, the token's session_expiry (zero when it named
// none) or 24 hours, whichever comes first (FR-014).
func (d *oidcDoor) issue(w http.ResponseWriter, r *http.Request, subject string, sessionExpiry time.Time) error {
	now := d.clock.Now()
	end := now.Add(min(d.sessionMax, oidcSignInCeiling))
	if !sessionExpiry.IsZero() && sessionExpiry.Before(end) {
		end = sessionExpiry
	}
	// A Max-Age of zero is no Max-Age at all, so under a second left is refused.
	maxAge := int(end.Unix() - now.Unix())
	if maxAge <= 0 {
		return errOIDCSignInExpired
	}

	expiry := strconv.FormatInt(end.Unix(), 10)
	sum := sha256.Sum256([]byte(d.issuer + "\n" + subject))
	digest := hex.EncodeToString(sum[:])
	mac, err := d.mac(oidcSignInLabel, digest, expiry)
	if err != nil {
		return err
	}
	setOIDCCookie(w, r, cookieOIDCSignIn,
		strings.Join([]string{expiry, digest, mac}, dashboardSessionSeparator), "/", maxAge)
	return nil
}

// clear takes the sign-in back from this one browser, as passwordDoor.clear does.
func (d *oidcDoor) clear(w http.ResponseWriter, r *http.Request) {
	setOIDCCookie(w, r, cookieOIDCSignIn, "", "/", -1)
}

// Verify is layer 1's question on this door.
func (d *oidcDoor) Verify(r *http.Request) (*access.VerifiedOperator, error) {
	refusal := errOIDCSignInMissing
	for _, c := range r.CookiesNamed(cookieOIDCSignIn) {
		if err := d.verifySignIn(c.Value); err != nil {
			refusal = err
			continue
		}
		return &access.VerifiedOperator{Email: oidcOperator, Owner: auth.CallerOperator}, nil
	}
	return nil, refusal
}

// verifySignIn runs the checks in passwordDoor.verifyValue's order: shape, then
// expiry, then the MAC.
func (d *oidcDoor) verifySignIn(value string) error {
	if value == "" {
		return errOIDCSignInMissing
	}
	parts := strings.Split(value, dashboardSessionSeparator)
	if len(parts) != 3 {
		return errOIDCSignInMalformed
	}
	rawExpiry, digest, mac := parts[0], parts[1], parts[2]

	expiry, err := strconv.ParseInt(rawExpiry, 10, 64)
	// The canonical spelling and no other.
	if err != nil || rawExpiry != strconv.FormatInt(expiry, 10) {
		return errOIDCSignInMalformed
	}
	if !d.clock.Now().Before(time.Unix(expiry, 0)) {
		return errOIDCSignInExpired
	}
	// A SHA-256 digest and a SHA-256 MAC are spelled alike.
	if !isHexMAC(digest) || !isHexMAC(mac) {
		return errOIDCSignInMalformed
	}
	want, err := d.mac(oidcSignInLabel, digest, rawExpiry)
	if err != nil {
		return err
	}
	if !hmac.Equal([]byte(want), []byte(mac)) {
		return errOIDCSignInMismatch
	}
	return nil
}

// oidcDoorOf is passwordDoorOf for this door, asking the built door and never
// the Config for the same reason.
func oidcDoorOf(door layer1) (*oidcDoor, bool) {
	if both, ok := door.(eitherDoor); ok {
		return both.oidc, true
	}
	d, ok := door.(*oidcDoor)
	return d, ok
}

// eitherDoor is layer 1 when a password and a provider are both configured
// (spec 021 US3), so the password stays a way in while the provider is down. It
// is still one door to the middleware: each half reads its own cookie, and
// nothing is checked here that the half does not check.
type eitherDoor struct {
	password *passwordDoor
	oidc     *oidcDoor
}

// Verify admits what either half admits. Neither half calls the provider.
func (d eitherDoor) Verify(r *http.Request) (*access.VerifiedOperator, error) {
	operator, passwordRefusal := d.password.Verify(r)
	if passwordRefusal == nil {
		return operator, nil
	}
	operator, oidcRefusal := d.oidc.Verify(r)
	if oidcRefusal == nil {
		return operator, nil
	}
	// The trail gets the reason for the cookie the request did carry.
	if errors.Is(passwordRefusal, errDashboardSessionMissing) {
		return nil, oidcRefusal
	}
	return nil, passwordRefusal
}

// clear ends both sign-ins on this browser: it may hold either or both, and one
// left behind is a Sign out that leaves the operator in.
func (d eitherDoor) clear(w http.ResponseWriter, r *http.Request) {
	d.password.clear(w, r)
	d.oidc.clear(w, r)
}

// setOIDCCookie is the one place this door's cookie attributes are written, so an
// issue and its deletion cannot drift apart. Secure follows the transport for
// passwordDoor.issue's reason.
func setOIDCCookie(w http.ResponseWriter, r *http.Request, name, value, path string, maxAge int) {
	//nolint:gosec // G124: Secure follows the transport deliberately.
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     path,
		MaxAge:   maxAge,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   r.TLS != nil,
	})
}
