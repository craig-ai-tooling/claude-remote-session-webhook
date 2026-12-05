// This file is the OpenID Connect half of layer 1 (spec 021): what the daemon
// learns from a provider, and the only client it calls one with.
package access

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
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
