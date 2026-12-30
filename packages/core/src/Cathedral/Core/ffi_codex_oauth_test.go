package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type codexMock func(*http.Request) (*http.Response, error)

func (m codexMock) RoundTrip(r *http.Request) (*http.Response, error) { return m(r) }
func oauthReply(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}
}

const oauthFixture = `{"access_token":"fake-access","refresh_token":"fake-refresh","token_type":"Bearer","expires_in":3600,"scope":"chatgpt.tokens.use.direct"}`

func oauthTestDaemon(t *testing.T) *cathedralDaemon {
	t.Helper()
	t.Setenv("OPENAI_CODEX_ACCESS_TOKEN", "")
	d := &cathedralDaemon{store: newCatalogTestStore(t)}
	t.Cleanup(func() { d.codexAction("disconnect", "") })
	return d
}

func loginFixture(t *testing.T, d *cathedralDaemon) (string, url.Values) {
	t.Helper()
	var start map[string]string
	json.Unmarshal([]byte(d.codexAction("start", "")), &start)
	u, err := url.Parse(start["auth_url"])
	if err != nil || u.Host != "auth.openai.com" || start["flow_id"] == "" {
		t.Fatal("start failed")
	}
	q := u.Query()
	if q.Get("state") == "" || q.Get("code_challenge_method") != "S256" || q.Get("client_id") != "dynamic_agent_client" || !strings.HasPrefix(q.Get("redirect_uri"), "http://127.0.0.1:") {
		t.Fatal("invalid login URL")
	}
	return start["flow_id"], q
}
func TestCodexLoopback(t *testing.T) {
	d := oauthTestDaemon(t)
	var calls atomic.Int32
	id, q := loginFixture(t, d)
	challenge := q.Get("code_challenge")
	redirect := q.Get("redirect_uri")
	d.codexAuth.transport = codexMock(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		r.ParseForm()
		sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
		if base64.RawURLEncoding.EncodeToString(sum[:]) != challenge || r.Form.Get("code") != "fake-code" || r.Form.Get("client_id") != "oaiapp_fake" || r.Form.Get("redirect_uri") != redirect || r.Form.Get("grant_type") != "authorization_code" {
			t.Error("bad code exchange")
		}
		return oauthReply(200, oauthFixture), nil
	})

	for _, tc := range []struct {
		state  string
		status int
	}{{"wrong", 400}, {q.Get("state"), 200}} {
		resp, err := http.Get(redirect + "?code=fake-code&client_id=oaiapp_fake&state=" + tc.state)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != tc.status {
			t.Fatal(resp.StatusCode)
		}
	}
	status := d.codexAction("status", id)
	if !strings.Contains(status, "connected") || strings.Contains(status, "fake-") || calls.Load() != 1 {
		t.Fatal(status)
	}
	s, err := d.codexSession()
	if err != nil || s.Refresh != "fake-refresh" {
		t.Fatal("missing session")
	}
	d.codexAction("disconnect", "")
	s, err = d.codexSession()
	if err != nil || s.Access != "" {
		t.Fatal("disconnect failed")
	}
}

func TestCodexCancelDuringExchange(t *testing.T) {
	d := oauthTestDaemon(t)
	entered := make(chan struct{})
	resume := make(chan struct{})
	d.codexAuth.transport = codexMock(func(*http.Request) (*http.Response, error) {
		close(entered)
		<-resume
		return oauthReply(200, oauthFixture), nil
	})
	id, q := loginFixture(t, d)
	done := make(chan struct{})
	go func() {
		defer close(done)
		resp, err := http.Get(q.Get("redirect_uri") + "?state=" + q.Get("state") + "&client_id=oaiapp_fake&code=fake")
		if err == nil {
			resp.Body.Close()
		}
	}()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("no callback")
	}
	d.codexAction("cancel", id)
	close(resume)
	<-done
	if s, _ := d.codexSession(); s.Access != "" {
		t.Fatal("cancelled session stored")
	}
}

func TestCodexRefreshAndRetry(t *testing.T) {
	d := oauthTestDaemon(t)
	if err := d.saveCodexSession(codexSession{Access: "old", Refresh: "fake", Client: "oaiapp_fake"}); err != nil {
		t.Fatal(err)
	}
	var refresh, requests atomic.Int32
	d.codexAuth.transport = codexMock(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "auth.openai.com" {
			r.ParseForm()
			if r.Form.Get("grant_type") != "refresh_token" {
				t.Error("expected refresh")
			}
			if refresh.Add(1) == 1 {
				return oauthReply(200, oauthFixture), nil
			}
			if r.Form.Get("refresh_token") != "fake-refresh" {
				t.Error("stale refresh")
			}
			return oauthReply(200, strings.Replace(oauthFixture, "fake-access", "rotated", 1)), nil
		}
		b, _ := io.ReadAll(r.Body)
		if string(b) != "fixture" {
			t.Error("body lost")
		}
		if requests.Add(1) == 1 {
			return oauthReply(401, ""), nil
		}
		if r.Header.Get("Authorization") != "Bearer rotated" {
			t.Error("stale access")
		}
		return oauthReply(200, ""), nil
	})
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if token, err := d.codexBearer(context.Background(), ""); err != nil || token != "fake-access" {
				t.Error("refresh failed")
			}
		}()
	}
	wg.Wait()
	if refresh.Load() != 1 {
		t.Fatal("duplicate refresh")
	}
	spec := &pluginLLMProviderSpec{chatGPT: true}
	req, _ := http.NewRequest("POST", codexResource+"/responses", strings.NewReader("fixture"))
	resp, err := d.providerHTTP(req, spec)
	if err != nil || resp.StatusCode != 200 || refresh.Load() != 2 || requests.Load() != 2 {
		t.Fatal("retry failed", err)
	}
	resp.Body.Close()
	req, _ = http.NewRequest("GET", "https://other.invalid/v1/models", nil)
	if _, err = d.providerHTTP(req, spec); err == nil {
		t.Fatal("unexpected resource allowed")
	}
}

func TestCodexCatalog(t *testing.T) {
	models, err := chatGPTModels([]byte(`{"models":[{"slug":"hidden","visibility":"hide"},{"slug":"example","visibility":"list","supported_reasoning_levels":[{"effort":"medium"}]}]}`))
	if err != nil || len(models) != 1 || models[0].ID != "example" || models[0].RecommendedAPI != "responses" || len(models[0].ThinkingModes) != 1 {
		t.Fatal(models, err)
	}
}
