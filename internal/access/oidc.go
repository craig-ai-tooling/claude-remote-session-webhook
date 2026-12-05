// This file is the OpenID Connect half of layer 1 (spec 021): what the daemon
// learns from a provider, and the only client it calls one with.
package access

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

// discoveryPath is where OpenID Connect Discovery publishes an issuer's
// metadata, appended to the issuer.
const discoveryPath = "/.well-known/openid-configuration"

// ErrOIDCDiscovery means the provider's metadata could not be obtained or could
// not be trusted. Every reason wrapped around it is authored here: the
// provider's own text never reaches an error.
var ErrOIDCDiscovery = errors.New("the identity provider's metadata could not be obtained")

// The other reasons a sign-in through the provider is refused, exported so the
// route can pick its audit reason. Like ErrOIDCDiscovery, nothing wrapped around
// them carries the code, the token, a claim or the provider's own words.
var (
	ErrOIDCExchange = errors.New("the authorization code could not be exchanged")
	ErrOIDCToken    = errors.New("the ID token was refused")
	// ErrOIDCMethod is apart from ErrOIDCToken because it is answered last: the
	// token is good, and the way the person signed in is not enough.
	ErrOIDCMethod = errors.New("the sign-in did not use a required authentication method")
)

// errRedirectRefused keeps every outbound fetch on the address that was
// checked. A followed redirect would carry the request, and at the token
// endpoint the client secret, somewhere nothing validated.
var errRedirectRefused = errors.New("access: the identity provider answered with a redirect")

// OIDCConfig is what the caller has already loaded about one provider. It is a
// type of this package's own so that access does not import config.
type OIDCConfig struct {
	// Issuer is compared byte for byte with the provider's own claim of it.
	Issuer      string
	ClientID    string
	RedirectURL string
	// ClientSecret is empty for a public client.
	ClientSecret []byte
	// RequiredAMR lists methods an ID token's `amr` must all name.
	RequiredAMR []string
}

// OIDCVerifier is the daemon's side of one provider. One per process: it holds
// the discovered metadata.
type OIDCVerifier struct {
	cfg    OIDCConfig
	client *http.Client
	clock  clock

	// mu is held across the discovery fetch, which makes it single-flight: a
	// waiter finds either the cached result or the stamped failure.
	mu       sync.Mutex
	metadata *providerMetadata
	failedAt time.Time

	// keysMu guards the one key set, built from the discovered jwks_uri. It must
	// outlive a request, or its cache and refetch floor would bound nothing.
	keysMu sync.Mutex
	keys   *keySet
}

// providerMetadata is the part of the discovery document this daemon uses.
type providerMetadata struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	JWKSURI               string `json:"jwks_uri"`
}

// NewOIDC builds the verifier and calls nobody: discovery waits for the first
// sign-in, so a provider that is down cannot stop the daemon starting.
func NewOIDC(cfg OIDCConfig) (*OIDCVerifier, error) {
	issuer, ok := trustedURL(cfg.Issuer)
	if !ok || issuer.RawQuery != "" || issuer.ForceQuery {
		return nil, errors.New("access: the configured OIDC issuer is not usable; refusing to start")
	}
	if cfg.ClientID == "" {
		return nil, errors.New("access: no OIDC client ID configured; refusing to start")
	}
	if cfg.RedirectURL == "" {
		return nil, errors.New("access: no OIDC redirect URL configured; refusing to start")
	}

	cfg.ClientSecret = slices.Clone(cfg.ClientSecret)
	cfg.RequiredAMR = slices.Clone(cfg.RequiredAMR)

	return &OIDCVerifier{
		cfg: cfg,
		client: &http.Client{
			Timeout:       fetchTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return errRedirectRefused },
		},
		clock: systemClock{},
	}, nil
}

// trustedURL accepts https, and http only on a loopback IP literal. A name is
// not accepted for http, because a resolver decides where a name goes.
func trustedURL(raw string) (*url.URL, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || strings.Contains(raw, "#") {
		return nil, false
	}
	switch u.Scheme {
	case "https":
		return u, true
	case "http":
		ip := net.ParseIP(u.Hostname())
		return u, ip != nil && ip.IsLoopback()
	default:
		return nil, false
	}
}

// AuthorizeURL is the address the browser is sent to for one sign-in attempt.
func (v *OIDCVerifier) AuthorizeURL(state, nonce, challenge string) (string, error) {
	md, err := v.discover(context.Background())
	if err != nil {
		return "", err
	}
	u, ok := trustedURL(md.AuthorizationEndpoint)
	if !ok {
		return "", fmt.Errorf("%w: the authorization endpoint is not usable", ErrOIDCDiscovery)
	}

	// An endpoint may carry a query of its own, which RFC 6749 requires be kept.
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", v.cfg.ClientID)
	q.Set("redirect_uri", v.cfg.RedirectURL)
	q.Set("scope", "openid email")
	q.Set("state", state)
	q.Set("nonce", nonce)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// discover answers the cached metadata, fetching it when there is none and the
// last failure is at least refetchFloor old.
func (v *OIDCVerifier) discover(ctx context.Context) (*providerMetadata, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	if v.metadata != nil {
		return v.metadata, nil
	}
	now := v.clock.Now()
	if !v.failedAt.IsZero() && now.Sub(v.failedAt) < refetchFloor {
		return nil, fmt.Errorf("%w: the refetch floor has not elapsed", ErrOIDCDiscovery)
	}

	md, err := v.fetchMetadata(ctx)
	if err != nil {
		v.failedAt = now
		return nil, err
	}
	v.metadata = md
	return md, nil
}

func (v *OIDCVerifier) fetchMetadata(ctx context.Context) (*providerMetadata, error) {
	// The result is shared with every later caller, so one request giving up
	// must not turn into a stamped failure. The client's timeout is the bound.
	req, err := http.NewRequestWithContext(context.WithoutCancel(ctx), http.MethodGet,
		strings.TrimSuffix(v.cfg.Issuer, "/")+discoveryPath, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: the metadata address is not usable", ErrOIDCDiscovery)
	}

	status, body, err := v.do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrOIDCDiscovery, err)
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("%w: the provider answered %d", ErrOIDCDiscovery, status)
	}

	var md providerMetadata
	if err := json.Unmarshal(body, &md); err != nil {
		return nil, fmt.Errorf("%w: it is not the documented JSON", ErrOIDCDiscovery)
	}
	if md.Issuer != v.cfg.Issuer {
		return nil, fmt.Errorf("%w: it names a different issuer", ErrOIDCDiscovery)
	}
	for _, endpoint := range []string{md.AuthorizationEndpoint, md.TokenEndpoint, md.JWKSURI} {
		if _, ok := trustedURL(endpoint); !ok {
			return nil, fmt.Errorf("%w: it names an endpoint that is not https", ErrOIDCDiscovery)
		}
	}
	return &md, nil
}

// Exchange trades an authorization code for the ID token. The access token
// beside it is never decoded: the daemon needs the identity and nothing else.
func (v *OIDCVerifier) Exchange(ctx context.Context, code, verifier string) (string, error) {
	md, err := v.discover(ctx)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrOIDCExchange, err)
	}

	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {v.cfg.RedirectURL},
		"code_verifier": {verifier},
		"client_id":     {v.cfg.ClientID},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, md.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", fmt.Errorf("%w: the token endpoint is not usable", ErrOIDCExchange)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if len(v.cfg.ClientSecret) > 0 {
		// client_secret_basic form-encodes both halves first (RFC 6749 §2.3.1).
		req.SetBasicAuth(url.QueryEscape(v.cfg.ClientID), url.QueryEscape(string(v.cfg.ClientSecret)))
	}

	status, body, err := v.do(req)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrOIDCExchange, err)
	}
	if status != http.StatusOK {
		return "", fmt.Errorf("%w: the provider answered %d", ErrOIDCExchange, status)
	}
	var answer struct {
		IDToken string `json:"id_token"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		return "", fmt.Errorf("%w: the answer is not the documented JSON", ErrOIDCExchange)
	}
	if answer.IDToken == "" {
		return "", fmt.Errorf("%w: the answer carries no ID token", ErrOIDCExchange)
	}
	return answer.IDToken, nil
}

// OIDCIdentity is what a verified ID token says about the person signing in.
// Whether that person is allowed in is the caller's question.
type OIDCIdentity struct {
	Subject string
	// Email is lower-cased, and empty unless the provider marked it verified.
	Email string
	AMR   []string
	// SessionExpiry is zero when the token names none.
	SessionExpiry time.Time
}

// idClaims is the members of an ID token this daemon reads.
type idClaims struct {
	claimSet
	Azp   string `json:"azp"`
	Nonce string `json:"nonce"`
	Sub   string `json:"sub"`
	// Raw, so that only the JSON literal true verifies an address.
	EmailVerified json.RawMessage `json:"email_verified"`
	AMR           []string        `json:"amr"`
	SessionExpiry *int64          `json:"session_expiry"`
}

// VerifyIDToken checks the signature first and reads the claims only after it
// (research R9). nonce is the one this sign-in attempt sent.
func (v *OIDCVerifier) VerifyIDToken(raw, nonce string) (OIDCIdentity, error) {
	ctx := context.Background()
	refuse := func(reason error) (OIDCIdentity, error) {
		return OIDCIdentity{}, fmt.Errorf("%w: %w", ErrOIDCToken, reason)
	}

	keys, err := v.keySet(ctx)
	if err != nil {
		return refuse(err)
	}
	// The same steps 1 to 5 the Access assertion takes, over the provider's keys.
	payload, err := (&Validator{keys: keys}).signedClaims(ctx, raw)
	if err != nil {
		return refuse(err)
	}

	var claims idClaims
	if err := json.Unmarshal(payload, &claims); err != nil {
		return refuse(errClaimsMalformed)
	}
	if claims.Iss != v.cfg.Issuer {
		return refuse(errors.New("it names another issuer"))
	}
	if !slices.Contains(claims.Aud, v.cfg.ClientID) {
		return refuse(errors.New("it was minted for another client"))
	}
	if len(claims.Aud) > 1 && claims.Azp != v.cfg.ClientID {
		return refuse(errors.New("it has several audiences and does not name this client as its authorized party"))
	}
	if err := (&Validator{clock: v.clock}).valid(&claims.claimSet); err != nil {
		return refuse(err)
	}
	// An empty expected nonce would match a token that carries none.
	if nonce == "" || subtle.ConstantTimeCompare([]byte(claims.Nonce), []byte(nonce)) != 1 {
		return refuse(errors.New("its nonce is not this attempt's"))
	}
	if claims.Sub == "" {
		return refuse(errors.New("it names no subject"))
	}
	for _, method := range v.cfg.RequiredAMR {
		if !slices.Contains(claims.AMR, method) {
			return OIDCIdentity{}, ErrOIDCMethod
		}
	}

	identity := OIDCIdentity{Subject: claims.Sub, AMR: claims.AMR}
	if string(claims.EmailVerified) == "true" {
		identity.Email = strings.ToLower(claims.Email)
	}
	if claims.SessionExpiry != nil {
		identity.SessionExpiry = time.Unix(*claims.SessionExpiry, 0)
	}
	return identity, nil
}

// keySet answers the cache over the provider's published keys, on the outbound
// client so its fetches carry the same bounds.
func (v *OIDCVerifier) keySet(ctx context.Context) (*keySet, error) {
	md, err := v.discover(ctx)
	if err != nil {
		return nil, err
	}

	v.keysMu.Lock()
	defer v.keysMu.Unlock()

	if v.keys == nil {
		keys, err := newKeySetAt(md.JWKSURI, v.client, v.clock)
		if err != nil {
			return nil, err
		}
		v.keys = keys
	}
	return v.keys, nil
}

// do sends one request on the bounded client and reads at most maxKeySetBytes of
// the answer. Its errors carry neither the address nor the transport's message,
// which quotes it.
func (v *OIDCVerifier) do(req *http.Request) (int, []byte, error) {
	resp, err := v.client.Do(req)
	if err != nil {
		return 0, nil, errors.New("the provider could not be reached")
	}

	// One byte past the limit, so a longer answer is refused and not truncated.
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxKeySetBytes+1))
	if cerr := resp.Body.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return 0, nil, errors.New("the provider's answer could not be read")
	}
	if int64(len(body)) > maxKeySetBytes {
		return 0, nil, fmt.Errorf("the provider's answer exceeds %d bytes", maxKeySetBytes)
	}
	return resp.StatusCode, body, nil
}
