package main

import (
	"os"
	"path/filepath"
	"testing"

	"flick.app/flickrt"
)

func TestFFIOpenStoreFailureReturnsError(t *testing.T) {
	// A parent path that is a regular file makes MkdirAll fail, which used
	// to terminate the process from inside the FFI boundary.
	blocker := filepath.Join(t.TempDir(), "blocker")
	if err := os.WriteFile(blocker, []byte("not a directory"), 0o600); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	if _, err := ffiOpenStore(nil, filepath.Join(blocker, "cathedral.db")); err == nil || err.Error() == "" {
		t.Fatalf("ffiOpenStore(bad path) error = %v, want a non-empty error", err)
	}
}

func TestFFIUnknownHandlesReturnErrorInsteadOfPanic(t *testing.T) {
	cases := []struct {
		name string
		call func() (flickrt.Value, error)
	}{
		{"db_query", func() (flickrt.Value, error) {
			return ffiDBQuery(nil, "h_missing", "SELECT 1", nil)
		}},
		{"db_exec", func() (flickrt.Value, error) {
			return ffiDBExec(nil, "h_missing", "DELETE FROM sessions", nil)
		}},
		{"crypto_seal", func() (flickrt.Value, error) {
			return ffiCryptoSeal(nil, "h_missing", "secret")
		}},
		{"session_context_data", func() (flickrt.Value, error) {
			return ffiSessionContextData(nil, "h_missing", "ses_1")
		}},
		{"trigger_cron_run", func() (flickrt.Value, error) {
			return ffiTriggerCronRun(nil, "h_missing", nil, "manual")
		}},
		{"start_terminal", func() (flickrt.Value, error) {
			return ffiStartTerminal(nil, "h_missing", "proj", "/tmp")
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := tc.call(); err == nil || err.Error() == "" {
				t.Fatalf("%s with unknown handle error = %v, want a non-empty error", tc.name, err)
			}
		})
	}
}

func TestFFIShutdownEntrypointsTolerateUnknownHandles(t *testing.T) {
	if result := ffiCancelAllTurns(nil, "h_missing"); result != flickrt.Unit {
		t.Fatalf("ffiCancelAllTurns(unknown) = %v, want Unit", result)
	}
	if result := ffiCloseStore(nil, "h_missing"); result != flickrt.Unit {
		t.Fatalf("ffiCloseStore(unknown) = %v, want Unit", result)
	}
	if got := ffiIsFake(nil, "h_missing"); got != false {
		t.Fatalf("ffiIsFake(unknown) = %v, want false", got)
	}
	if handle := ffiCreateDaemon(nil, "h_missing", "", "", false); handle != "" {
		t.Fatalf("ffiCreateDaemon(unknown store) = %q, want empty handle", handle)
	}
}

func TestFFICloseStoreDeletesHandle(t *testing.T) {
	handleValue, err := ffiOpenStore(nil, filepath.Join(t.TempDir(), "cathedral.db"))
	if err != nil {
		t.Fatalf("ffiOpenStore error = %v, want success", err)
	}
	handle, _ := handleValue.(string)
	if handle == "" {
		t.Fatalf("ffiOpenStore handle = %q, want a non-empty handle", handle)
	}
	if _, ok := lookupStore(handle); !ok {
		t.Fatalf("lookupStore(%q) = (_, false) before close, want the open store", handle)
	}
	if closed := ffiCloseStore(nil, handle); closed != flickrt.Unit {
		t.Fatalf("ffiCloseStore = %v, want Unit", closed)
	}
	if _, ok := lookupStore(handle); ok {
		t.Fatal("lookupStore still finds the handle after close, want it deleted from the registry")
	}
	// A second close and any later use must fail cleanly, not crash.
	if closed := ffiCloseStore(nil, handle); closed != flickrt.Unit {
		t.Fatalf("second ffiCloseStore = %v, want Unit", closed)
	}
	if _, err := ffiDBQuery(nil, handle, "SELECT 1", nil); err == nil {
		t.Fatalf("ffiDBQuery after close error = %v, want an error", err)
	}
}
