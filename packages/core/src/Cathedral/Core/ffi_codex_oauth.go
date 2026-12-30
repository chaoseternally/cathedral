package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"flick.app/flickrt"
	"github.com/google/uuid"
)

const (
	codexVaultKey    = "codex_oauth_token"
	codexResource    = "https://api.openai.com/v1"
	codexIssuer      = "https://auth.openai.com"
	codexDirectScope = "chatgpt.tokens.use.direct"
)

// Keep the rotating token pair and its registration in a single sealed row.
type codexSession struct {
	Access  string
	Refresh string
	Client  string
	Host    string
	Expires time.Time
}
type codexLogin struct {
	id, status, message string
	stop                context.CancelFunc
}
type codexAuth struct {
	mu        sync.Mutex
	flow      *codexLogin
	refresh   sync.Mutex
	transport http.RoundTripper
}

func (a *codexAuth) client() *http.Client {
	return &http.Client{Transport: a.transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func randomOAuthValue() string {
	var raw [32]byte
	rand.Read(raw[:])
	return base64.RawURLEncoding.EncodeToString(raw[:])
}

func (d *cathedralDaemon) codexSession() (codexSession, error) {
	var s codexSession
	raw, ok, err := d.store.getSetting(codexVaultKey)
	if err != nil {
		return s, errors.New("Cannot open ChatGPT credentials")
	}
	if ok && raw != "" && json.Unmarshal([]byte(raw), &s) != nil {
		return s, errors.New("Invalid ChatGPT credentials. Sign in again.")
	}
	return s, nil
}

func (d *cathedralDaemon) saveCodexSession(s codexSession) error {
	data, err := json.Marshal(s)
	if err != nil || d.store.setSetting(codexVaultKey, string(data)) != nil {
		return errors.New("Could not save ChatGPT credentials")
	}
	return nil
}

func (a *codexAuth) exchange(ctx context.Context, s codexSession, form url.Values) (codexSession, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	form.Set("client_id", s.Client)
	form.Set("resource", codexResource)
	req, err := http.NewRequestWithContext(ctx, "POST", codexIssuer+"/api/accounts/oauth/token", strings.NewReader(form.Encode()))
	if err != nil {
		return s, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := a.client().Do(req)
	if err != nil {
		return s, errors.New("ChatGPT token endpoint unavailable")
	}
	defer resp.Body.Close()
	var t struct {
		Access  string `json:"access_token"`
		Refresh string `json:"refresh_token"`
		Expires int    `json:"expires_in"`
		Scope   string `json:"scope"`
		Type    string `json:"token_type"`
		Error   string `json:"error"`
	}
	err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&t)
	if t.Error == "invalid_grant" || t.Error == "invalid_client" {
		return s, errors.New("ChatGPT authorization expired or rejected. Sign in again.")
	}
	if err != nil || resp.StatusCode != 200 || t.Access == "" || !strings.EqualFold(t.Type, "Bearer") || t.Expires <= 0 {
		return s, errors.New("ChatGPT token exchange failed")
	}
	if (s.Access == "" || t.Scope != "") && !slices.Contains(strings.Fields(t.Scope), codexDirectScope) {
		return s, errors.New("ChatGPT did not grant direct model access")
	}
	if t.Refresh != "" {
		s.Refresh = t.Refresh
	}
	if s.Refresh == "" {
		return s, errors.New("ChatGPT did not grant offline access")
	}
	s.Access = t.Access
	s.Expires = time.Now().Add(time.Duration(t.Expires) * time.Second)
	return s, nil
}

func (d *cathedralDaemon) startCodexLogin() (string, error) {
	a := &d.codexAuth
	if strings.TrimSpace(os.Getenv("OPENAI_CODEX_ACCESS_TOKEN")) != "" {
		return "", errors.New("OPENAI_CODEX_ACCESS_TOKEN overrides browser sign-in")
	}
	s, err := d.codexSession()
	if err != nil {
		return "", err
	}
	if s.Host == "" {
		s.Host = "urn:uuid:" + uuid.NewString()
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return "", errors.New("Could not open local ChatGPT callback")
	}
	redirect := "http://" + ln.Addr().String() + "/auth/callback"
	state, verifier := randomOAuthValue(), randomOAuthValue()
	hash := sha256.Sum256([]byte(verifier))
	q := url.Values{
		"client_id": {"dynamic_agent_client"}, "agent_name_hint": {"Cathedral"}, "ext_agent_host_id": {s.Host},
		"response_type": {"code"}, "redirect_uri": {redirect}, "resource": {codexResource},
		"scope": {"openid profile email offline_access resource.invoke " + codexDirectScope},
		"state": {state}, "nonce": {randomOAuthValue()}, "code_challenge_method": {"S256"},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(hash[:])},
	}
	if s.Client != "" {
		q.Set("client_id", s.Client)
		q.Del("agent_name_hint")
	}
	if a.flow != nil {
		a.flow.stop()
	}
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Minute)
	f := &codexLogin{id: randomOAuthValue(), status: "pending", stop: stop}
	a.flow = f
	server := &http.Server{ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 25 * time.Second, MaxHeaderBytes: 8192}
	server.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		p := r.URL.Query()
		if r.Method != "GET" || r.Host != ln.Addr().String() || r.URL.Path != "/auth/callback" || len(p["state"]) != 1 || p.Get("state") != state || (p.Has("iss") && p.Get("iss") != codexIssuer) {
			http.Error(w, "Invalid sign-in callback", 400)
			return
		}
		a.mu.Lock()
		if a.flow != f || f.status != "pending" || ctx.Err() != nil {
			a.mu.Unlock()
			http.Error(w, "Expired sign-in", 410)
			return
		}
		f.status = "verifying"
		a.mu.Unlock()
		client := firstNonEmpty(p.Get("client_id"), s.Client)
		var issued codexSession
		var failure error
		switch {
		case p.Has("error"):
			failure = errors.New("ChatGPT sign-in declined")
		case !strings.HasPrefix(client, "oaiapp_") || (s.Client != "" && client != s.Client) || p.Get("code") == "":
			failure = errors.New("Incomplete ChatGPT registration")
		default:
			issued, failure = a.exchange(ctx, codexSession{Client: client, Host: s.Host}, url.Values{"grant_type": {"authorization_code"}, "code": {p.Get("code")}, "code_verifier": {verifier}, "redirect_uri": {redirect}})
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.flow != f || ctx.Err() != nil {
			http.Error(w, "Expired sign-in", 410)
			return
		}
		defer stop()
		if failure == nil {
			failure = d.saveCodexSession(issued)
		}
		if failure != nil {
			f.status = "error"
			f.message = failure.Error()
			http.Error(w, f.message, 400)
			return
		}
		d.invalidateModelCache()
		f.status = "connected"
		io.WriteString(w, "Connected to Cathedral. You can close this tab.")
	})
	go func() {
		<-ctx.Done()
		ln.Close()
		a.mu.Lock()
		if a.flow == f && (f.status == "pending" || f.status == "verifying") {
			f.status = "error"
			f.message = "ChatGPT sign-in timed out"
		}
		a.mu.Unlock()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		server.Shutdown(shutdown)
	}()
	go func() {
		if err := server.Serve(ln); err != nil && ctx.Err() == nil {
			stop()
		}
	}()
	return codexIssuer + "/api/accounts/authorize?" + q.Encode(), nil
}

func (d *cathedralDaemon) codexAction(action, id string) string {
	a := &d.codexAuth
	a.mu.Lock()
	defer a.mu.Unlock()
	out := map[string]string{"status": "expired"}
	switch action {
	case "start":
		link, err := d.startCodexLogin()
		if err != nil {
			out["status"] = "error"
			out["message"] = err.Error()
		} else {
			out["auth_url"] = link
			out["flow_id"] = a.flow.id
			out["status"] = "pending"
		}
	case "disconnect":
		if a.flow != nil {
			a.flow.stop()
			a.flow = nil
		}
		_, err := d.store.db.Exec("DELETE FROM settings WHERE key IN (?, 'codex_access_token','codex_refresh_token','codex_pkce_verifier')", codexVaultKey)
		if err != nil {
			return ""
		}
		d.invalidateModelCache()
		out["status"] = "disconnected"
	case "status", "cancel":
		if f := a.flow; f != nil && f.id == id {
			if action == "cancel" && (f.status == "pending" || f.status == "verifying") {
				f.status = "cancelled"
				f.stop()
			}
			out["status"] = f.status
			out["message"] = f.message
		}
	}
	b, _ := json.Marshal(out)
	return string(b)
}

func ffiCodexOAuth(_ *flickrt.Fiber, daemon, action, id flickrt.Value) flickrt.Value {
	return takeDaemon(daemon).codexAction(flickrt.AsString(action), flickrt.AsString(id))
}

// Serialize refreshes, but never hold the login lock across the network.
// An old refresh must not resurrect a disconnected or replaced session.
func (d *cathedralDaemon) codexBearer(ctx context.Context, rejected string) (string, error) {
	a := &d.codexAuth
	a.refresh.Lock()
	defer a.refresh.Unlock()
	s, err := d.codexSession()
	if err != nil {
		return "", err
	}
	if s.Access == "" {
		return "", errors.New("Sign in to ChatGPT again")
	}
	if time.Until(s.Expires) > time.Minute && s.Access != rejected {
		return s.Access, nil
	}
	next, err := a.exchange(ctx, s, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {s.Refresh}})
	if err != nil {
		return "", err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	current, err := d.codexSession()
	if err != nil || current.Access != s.Access || current.Refresh != s.Refresh {
		return "", errors.New("ChatGPT session changed")
	}
	if err = d.saveCodexSession(next); err != nil {
		return "", err
	}
	return next.Access, nil
}

func (d *cathedralDaemon) providerHTTP(req *http.Request, spec *pluginLLMProviderSpec) (*http.Response, error) {
	if !spec.chatGPT {
		return http.DefaultClient.Do(req)
	}
	if req.URL.Scheme != "https" || req.URL.Host != "api.openai.com" || (req.URL.Path != "/v1/models" && req.URL.Path != "/v1/responses") {
		return nil, errors.New("Invalid ChatGPT resource")
	}
	token, err := d.codexBearer(req.Context(), "")
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := d.codexAuth.client().Do(req)
	if err != nil || resp.StatusCode != 401 {
		return resp, err
	}
	resp.Body.Close()
	token, err = d.codexBearer(req.Context(), token)
	if err != nil {
		return nil, err
	}
	retry := req.Clone(req.Context())
	if req.Body != nil {
		retry.Body, err = req.GetBody()
		if err != nil {
			return nil, err
		}
	}
	retry.Header.Set("Authorization", "Bearer "+token)
	return d.codexAuth.client().Do(retry)
}

func chatGPTModels(raw []byte) ([]modelInfo, error) {
	var c struct {
		Models []struct {
			Slug       string
			Visibility string
			Name       string                    `json:"display_name"`
			Limit      int                       `json:"context_window"`
			Default    string                    `json:"default_reasoning_level"`
			Levels     []struct{ Effort string } `json:"supported_reasoning_levels"`
		}
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, err
	}
	var result []modelInfo
	for _, m := range c.Models {
		if m.Visibility != "list" || m.Slug == "" {
			continue
		}
		item := modelInfo{ID: m.Slug, Name: firstNonEmpty(m.Name, m.Slug), Provider: "openai-codex", ContextLimit: m.Limit, DefaultThinking: m.Default, RecommendedAPI: "responses"}
		for _, l := range m.Levels {
			if l.Effort != "" {
				item.ThinkingModes = append(item.ThinkingModes, l.Effort)
			}
		}
		result = append(result, item)
	}
	if len(result) == 0 {
		return nil, errors.New("ChatGPT returned no available models")
	}
	return result, nil
}
