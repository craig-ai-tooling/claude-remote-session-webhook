package auth_test

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/nctiggy/claude-remote-session-webhook/internal/auth"
)

const readerSecret = "test-only-reader-secret-for-auth"

func newTwoKeyAuth(t *testing.T) *auth.Authenticator {
	t.Helper()
	a, err := newAuth(t).WithStatusSecret([]byte(readerSecret))
	if err != nil {
		t.Fatalf("WithStatusSecret() = %v; want an authenticator", err)
	}
	return a
}

func statusRequest(t *testing.T, secret string) *http.Request {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, "/status", nil)
	r.Header.Set(auth.HeaderTimestamp, strconv.FormatInt(testTimestamp, 10))
	r.Header.Set(auth.HeaderSignature, signatureOverRequest(t, secret, http.MethodGet, "/status", testTimestamp, ""))
	return r
}

func TestStatusKeyNamesTheReader(t *testing.T) {
	t.Parallel()
	a := newTwoKeyAuth(t)

	reader, err := a.Verify(statusRequest(t, readerSecret))
	if err != nil {
		t.Fatalf("Verify(reader key) = %v; want accepted", err)
	}
	if reader.ID != auth.CallerStatusReader || !reader.StatusOnly() {
		t.Errorf("reader key named %q (StatusOnly=%v); want %q and true", reader.ID, reader.StatusOnly(), auth.CallerStatusReader)
	}

	// The main key still names the operator, and the reader key does not widen it.
	op, err := a.Verify(statusRequest(t, testSecret))
	if err != nil || op.ID != auth.CallerOperator || op.StatusOnly() {
		t.Errorf("Verify(main key) = %+v, %v; want the operator, not status-only", op, err)
	}
}

func TestStatusKeyRefusals(t *testing.T) {
	t.Parallel()
	a := newTwoKeyAuth(t)

	t.Run("a third key", func(t *testing.T) {
		t.Parallel()
		if r := verifyReason(t, newTwoKeyAuth(t), statusRequest(t, otherSecret)); r == nil {
			t.Fatal("a request signed with an unknown key was accepted")
		}
	})
	t.Run("replay", func(t *testing.T) {
		t.Parallel()
		if _, err := a.Verify(statusRequest(t, readerSecret)); err != nil {
			t.Fatalf("first use = %v", err)
		}
		if _, err := a.Verify(statusRequest(t, readerSecret)); err == nil {
			t.Fatal("a replayed reader request was accepted")
		}
	})
	t.Run("stale", func(t *testing.T) {
		t.Parallel()
		stale, err := newAuthDrifting(t, 2*testWindow).WithStatusSecret([]byte(readerSecret))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := stale.Verify(statusRequest(t, readerSecret)); err == nil {
			t.Fatal("a stale reader request was accepted")
		}
	})
	t.Run("bad signature", func(t *testing.T) {
		t.Parallel()
		r := statusRequest(t, readerSecret)
		r.Header.Set(auth.HeaderSignature, "sha256=00")
		if _, err := newTwoKeyAuth(t).Verify(r); err == nil {
			t.Fatal("a forged reader signature was accepted")
		}
	})
	t.Run("without a status key the reader key is just wrong", func(t *testing.T) {
		t.Parallel()
		if _, err := newAuth(t).Verify(statusRequest(t, readerSecret)); err == nil {
			t.Fatal("the reader key was accepted by an authenticator that has none")
		}
	})
}

func TestWithStatusSecretRejects(t *testing.T) {
	t.Parallel()
	for name, secret := range map[string][]byte{
		"empty":           nil,
		"the main secret": []byte(testSecret),
	} {
		if _, err := newAuth(t).WithStatusSecret(secret); err == nil {
			t.Errorf("WithStatusSecret(%s) = nil error; want a refusal", name)
		}
	}
}
