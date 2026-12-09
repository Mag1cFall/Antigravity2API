package antigravity

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

// TestLoginLoopbackCallbackOrPaste 验证回环登录同时等待浏览器回调与粘贴的回调地址，先到的授权码以同一个 redirect_uri 与 PKCE verifier 换取 token
func TestLoginLoopbackCallbackOrPaste(t *testing.T) {
	var form url.Values
	tokens := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		form = r.PostForm
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"access_token":"at","refresh_token":"rt","token_type":"Bearer","expires_in":3600}`))
	}))
	defer tokens.Close()
	config := oauth2.Config{ClientID: "client", Endpoint: oauth2.Endpoint{AuthURL: "https://accounts.example/auth", TokenURL: tokens.URL}}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for name, deliver := range map[string]func(callback string, pasted chan<- string){
		"paste": func(callback string, pasted chan<- string) { pasted <- callback },
		"blank-line-then-paste": func(callback string, pasted chan<- string) {
			go ReadPasted(strings.NewReader("\n  \n"+callback+"\n"), pasted)
		},
		"callback": func(callback string, _ chan<- string) {
			go (&http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Get(callback)
		},
	} {
		pasted := make(chan string, 1)
		var redirect string
		token, err := loginLoopback(ctx, config, nil, func(link string) error {
			parsed, _ := url.Parse(link)
			query := parsed.Query()
			redirect = query.Get("redirect_uri")
			deliver(redirect+"?code="+name+"-code&state="+query.Get("state"), pasted)
			return nil
		}, pasted)
		if err != nil || token.AccessToken != "at" {
			t.Fatalf("%s: token = %+v, error = %v", name, token, err)
		}
		if form.Get("code") != name+"-code" || form.Get("redirect_uri") != redirect || form.Get("code_verifier") == "" {
			t.Errorf("%s: token request = %v, redirect_uri want %s", name, form, redirect)
		}
	}
}

// TestLoginLoopbackOpenFailureKeepsPaste 验证可以粘贴回调地址时，打开浏览器失败不结束登录，粘贴的授权码照常换取 token
func TestLoginLoopbackOpenFailureKeepsPaste(t *testing.T) {
	tokens := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"access_token":"at","refresh_token":"rt","token_type":"Bearer","expires_in":3600}`))
	}))
	defer tokens.Close()
	config := oauth2.Config{ClientID: "client", Endpoint: oauth2.Endpoint{AuthURL: "https://accounts.example/auth", TokenURL: tokens.URL}}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pasted := make(chan string, 1)
	token, err := loginLoopback(ctx, config, nil, func(link string) error {
		parsed, _ := url.Parse(link)
		pasted <- parsed.Query().Get("redirect_uri") + "?code=pasted-code&state=" + parsed.Query().Get("state")
		return errors.New(`exec: "xdg-open": executable file not found in $PATH`)
	}, pasted)
	if err != nil || token.AccessToken != "at" {
		t.Fatalf("token = %+v, error = %v", token, err)
	}
	if _, err := loginLoopback(ctx, config, nil, func(string) error { return errors.New("no browser") }, nil); err == nil {
		t.Error("open failure without a paste channel should end the login")
	}
}
