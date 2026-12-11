package main

import (
	"context"
	"errors"
	"flick.app/flickrt"
	"os"
	"os/exec"
	"strings"
)

// acpAgyDialect is Antigravity's (`agy acp`) dialect. Its specifics are
// launch-time only: ambient GEMINI_API_KEY / GOOGLE_API_KEY switch `agy`
// off Google OAuth (subscription models then return 401), so they are
// scrubbed from the child environment, and its login is a browser flow
// that would block stdio, so ACP `authenticate` is skipped entirely and
// an auth failure surfaces unchanged.
type acpAgyDialect struct{ acpPlainDialect }

func (acpAgyDialect) launch(provider, workspaceDir string) (acpLaunchSpec, error) {
	bin, err := exec.LookPath("agy")
	if err != nil {
		return acpLaunchSpec{}, errors.New("agy CLI not found in PATH for agy-acp provider")
	}
	return acpLaunchSpec{
		provider: provider,
		bin:      bin,
		args:     []string{"acp"},
		cmdDir:   workspaceDir,
		env:      acpAgyDialect{}.scrubEnv(os.Environ()),
	}, nil
}

// scrubEnv drops the ambient API keys that switch `agy` off OAuth login.
func (acpAgyDialect) scrubEnv(raw []string) []string {
	env := make([]string, 0, len(raw))
	for _, kv := range raw {
		if strings.HasPrefix(kv, "GEMINI_API_KEY=") || strings.HasPrefix(kv, "GOOGLE_API_KEY=") {
			continue
		}
		env = append(env, kv)
	}
	return env
}

func (acpAgyDialect) skipAuthenticate() bool { return true }

// agyACPEnv is the scrubbed environment for the agy child process.
func agyACPEnv() []string {
	return acpAgyDialect{}.scrubEnv(os.Environ())
}

// ffiModelContextLimit is cache-first: a read of `/context` must not stall the
// single HTTP worker on a provider call. A stale catalog refreshes in the
// background and the next request sees it.
func ffiModelContextLimit(_ *flickrt.Fiber, daemonVal, providerVal, modelVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	provider := strings.TrimSpace(flickrt.AsString(providerVal))
	model := strings.TrimSpace(flickrt.AsString(modelVal))
	if model == "" {
		return int32(0)
	}
	if provider == "fake" {
		if info, ok := d.findCatalogModel(context.Background(), provider, model); ok {
			return int32(info.ContextLimit)
		}
		return int32(0)
	}
	d.modelsMu.Lock()
	limit := 0
	for _, info := range d.cachedModels {
		if info.ID == model && (provider == "" || info.Provider == provider) {
			limit = info.ContextLimit
			break
		}
	}
	fresh := d.modelCatalogFreshLocked()
	d.modelsMu.Unlock()
	if !fresh && provider != "" && d.providerConfigured(provider) {
		// ensureModelCatalog takes modelsFetchMu itself; locking it here as
		// well deadlocks this goroutine forever and wedges every later
		// catalog read behind it.
		go d.ensureModelCatalog(context.Background())
	}
	return int32(limit)
}
