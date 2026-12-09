package antigravity

import (
	"context"
	"encoding/base64"
	"errors"
	"net/url"
	"testing"
)

// TestAuthURLMatchesOfficial 验证个人浏览器、个人终端与企业 WIF 授权链接参数与官方 2.39.0 一致
func TestAuthURLMatchesOfficial(t *testing.T) {
	stopErr := errors.New("captured")

	var browserLink string
	_, err := LoginBrowser(context.Background(), nil, func(link string) error {
		browserLink = link
		return stopErr
	})
	if !errors.Is(err, stopErr) {
		t.Fatalf("LoginBrowser err = %v, want %v", err, stopErr)
	}
	checkConsumerURL(t, "browser", browserLink)

	var terminalLink string
	_, err = LoginTerminal(context.Background(), nil, func(link string) (string, error) {
		terminalLink = link
		return "", stopErr
	})
	if !errors.Is(err, stopErr) {
		t.Fatalf("LoginTerminal err = %v, want %v", err, stopErr)
	}
	checkConsumerURL(t, "terminal", terminalLink)

	var wifLink string
	_, err = LoginWIF(context.Background(), "projects/123/locations/global/workloadIdentityPools/p/providers/idp", nil, func(link string) error {
		wifLink = link
		return stopErr
	})
	if !errors.Is(err, stopErr) {
		t.Fatalf("LoginWIF err = %v, want %v", err, stopErr)
	}
	parsed, err := url.Parse(wifLink)
	if err != nil {
		t.Fatal(err)
	}
	q := parsed.Query()
	if got := q.Get("provider_name"); got != "projects/123/locations/global/workloadIdentityPools/p/providers/idp" {
		t.Fatalf("wif provider_name = %q", got)
	}
	if q.Has("provider") {
		t.Fatal("wif auth URL must not carry legacy provider param")
	}
	if q.Has("approval_prompt") {
		t.Fatal("wif auth URL must not carry approval_prompt")
	}
	checkState32(t, "wif", q.Get("state"))
}

func checkConsumerURL(t *testing.T, name, raw string) {
	t.Helper()
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("%s: parse %q: %v", name, raw, err)
	}
	q := parsed.Query()
	if q.Get("prompt") != "consent" {
		t.Fatalf("%s: prompt = %q, want consent", name, q.Get("prompt"))
	}
	if q.Has("approval_prompt") {
		t.Fatalf("%s: must not include approval_prompt=%q", name, q.Get("approval_prompt"))
	}
	if q.Get("access_type") != "offline" || q.Get("code_challenge_method") != "S256" || q.Get("response_type") != "code" {
		t.Fatalf("%s: unexpected oauth params: %v", name, q)
	}
	checkState32(t, name, q.Get("state"))
}

func checkState32(t *testing.T, name, state string) {
	t.Helper()
	decoded, err := base64.RawURLEncoding.DecodeString(state)
	if err != nil {
		t.Fatalf("%s: decode state %q: %v", name, state, err)
	}
	if len(decoded) != 32 {
		t.Fatalf("%s: state length = %d bytes, want 32", name, len(decoded))
	}
}
