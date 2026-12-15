package main

import (
	"os"
	"path/filepath"
	"testing"

	"flick.app/flickrt"
)

// resultParts unpacks a flickrt.Result value into its tag and string payload.
func resultParts(t *testing.T, value flickrt.Value) (string, string) {
	t.Helper()
	data, ok := value.(*flickrt.Data)
	if !ok {
		t.Fatalf("result = %T(%v), want *flickrt.Data", value, value)
	}
	fields := data.Fields()
	if len(fields) != 1 {
		t.Fatalf("result tag %q has %d fields, want 1", data.Tag, len(fields))
	}
	payload, _ := fields[0].(string)
	return data.Tag, payload
}

func TestFFIOpenStoreFailureReturnsErr(t *testing.T) {
	// A parent path that is a regular file makes MkdirAll fail, which used
	// to terminate the process from inside the FFI boundary.
	blocker := filepath.Join(t.TempDir(), "blocker")
	if err := os.WriteFile(blocker, []byte("not a directory"), 0o600); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	result := ffiOpenStore(nil, filepath.Join(blocker, "cathedral.db"))
	tag, message := resultParts(t, result)
	if tag != "Failure" || message == "" {
		t.Fatalf("ffiOpenStore(bad path) = (%q, %q), want Failure with a message", tag, message)
	}
}

func TestFFIUnknownHandlesReturnErrInsteadOfPanic(t *testing.T) {
	cases := []struct {
		name string
		call func() flickrt.Value
	}{
		{"db_query", func() flickrt.Value {
			return ffiDBQuery(nil, "h_missing", "SELECT 1", nil)
		}},
		{"db_exec", func() flickrt.Value {
			return ffiDBExec(nil, "h_missing", "DELETE FROM sessions", nil)
		}},
		{"crypto_seal", func() flickrt.Value {
			return ffiCryptoSeal(nil, "h_missing", "secret")
		}},
		{"session_context_data", func() flickrt.Value {
			return ffiSessionContextData(nil, "h_missing", "ses_1")
		}},
		{"trigger_cron_run", func() flickrt.Value {
			return ffiTriggerCronRun(nil, "h_missing", nil, "manual")
		}},
		{"start_terminal", func() flickrt.Value {
			return ffiStartTerminal(nil, "h_missing", "proj", "/tmp")
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tag, message := resultParts(t, tc.call())
			if tag != "Failure" || message == "" {
				t.Fatalf("%s with unknown handle = (%q, %q), want Failure with a message", tc.name, tag, message)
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
	result := ffiOpenStore(nil, filepath.Join(t.TempDir(), "cathedral.db"))
	tag, handle := resultParts(t, result)
	if tag != "Success" || handle == "" {
		t.Fatalf("ffiOpenStore = (%q, %q), want Success with a handle", tag, handle)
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
	if tag, _ := resultParts(t, ffiDBQuery(nil, handle, "SELECT 1", nil)); tag != "Failure" {
		t.Fatalf("ffiDBQuery after close = %q, want Failure", tag)
	}
}
