package main

import (
	"bytes"
	"compress/gzip"
	"crypto/aes"
	"crypto/cipher"
	"database/sql"
	"encoding/base64"
	"errors"
	"flick.app/flickrt"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

// ============================================================================
// Thin SQLite, crypto and gzip primitives.
//
// Flick owns every SQL statement, the schema and the domain mapping; this file
// only binds parameters, scans typed cells and wraps AES-256-GCM and gzip.
// ============================================================================

// sqlParam is the wire shape of Ffi.SqlParamData: one bound parameter. `kind`
// is "null", "int", "text" or "bool"; an unused int/text/bool holds its zero.
func sqlParamFromValue(value flickrt.Value) any {
	rec := flickrt.AsRecord(value)
	switch flickrt.FieldString(rec.Get("param_kind")) {
	case "null":
		return nil
	case "int":
		return int64(flickrt.FieldInt(rec.Get("int_value")))
	case "bool":
		return flickrt.FieldBool(rec.Get("bool_value"))
	default:
		return flickrt.FieldString(rec.Get("text_value"))
	}
}

func sqlParamsFromValue(value flickrt.Value) []any {
	items := valuesFromList(value)
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, sqlParamFromValue(item))
	}
	return out
}

// sqlCell keeps SQL NULL distinct from the empty string: None is NULL.
func sqlCell(value any) flickrt.Value {
	switch item := value.(type) {
	case nil:
		return flickrt.None
	case []byte:
		if item == nil {
			return flickrt.None
		}
		return flickrt.Some(string(item))
	case string:
		return flickrt.Some(item)
	case int64:
		return flickrt.Some(strconv.FormatInt(item, 10))
	case float64:
		return flickrt.Some(strconv.FormatFloat(item, 'g', -1, 64))
	case bool:
		if item {
			return flickrt.Some("1")
		}
		return flickrt.Some("0")
	case time.Time:
		return flickrt.Some(item.UTC().Format(time.RFC3339Nano))
	default:
		return flickrt.Some(fmt.Sprint(item))
	}
}

func scanRows(rows *sql.Rows) (flickrt.Value, error) {
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	columnValues := make([]flickrt.Value, 0, len(columns))
	for _, column := range columns {
		columnValues = append(columnValues, column)
	}
	out := []flickrt.Value{}
	raw := make([]any, len(columns))
	pointers := make([]any, len(columns))
	for index := range raw {
		pointers[index] = &raw[index]
	}
	for rows.Next() {
		if err := rows.Scan(pointers...); err != nil {
			return nil, err
		}
		row := make([]flickrt.Value, 0, len(columns))
		for _, cell := range raw {
			row = append(row, sqlCell(cell))
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return flatRecord(
		[]string{"columns", "rows"},
		[]flickrt.Value{columnValues, out},
	), nil
}

// ffiDBQuery runs one SELECT with positional parameters.
func ffiDBQuery(_ *flickrt.Fiber, storeVal, sqlVal, paramsVal flickrt.Value) (flickrt.Value, error) {
	store, ok := lookupStore(storeVal)
	if !ok {
		return nil, errors.New("cathedral: unknown store handle")
	}
	rows, err := store.reader().Query(flickrt.AsString(sqlVal), sqlParamsFromValue(paramsVal)...)
	if err != nil {
		return nil, err
	}
	result, err := scanRows(rows)
	if err != nil {
		return nil, err
	}
	return result, nil
}

// ffiDBExec runs INSERT/UPDATE/DELETE/DDL and reports affected rows.
func ffiDBExec(_ *flickrt.Fiber, storeVal, sqlVal, paramsVal flickrt.Value) (flickrt.Value, error) {
	store, ok := lookupStore(storeVal)
	if !ok {
		return nil, errors.New("cathedral: unknown store handle")
	}
	result, err := store.db.Exec(flickrt.AsString(sqlVal), sqlParamsFromValue(paramsVal)...)
	if err != nil {
		return nil, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return nil, err
	}
	return int32(affected), nil
}

// ffiDBExecBatch runs the statements in one transaction; any failure rolls the
// whole batch back, so a migration never leaves half a schema behind.
func ffiDBExecBatch(_ *flickrt.Fiber, storeVal, statementsVal flickrt.Value) (flickrt.Value, error) {
	store, ok := lookupStore(storeVal)
	if !ok {
		return nil, errors.New("cathedral: unknown store handle")
	}
	db := store.db
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	total := int64(0)
	for _, item := range valuesFromList(statementsVal) {
		rec := flickrt.AsRecord(item)
		result, err := tx.Exec(flickrt.FieldString(rec.Get("sql")), sqlParamsFromValue(rec.Get("params"))...)
		if err != nil {
			return nil, err
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return nil, err
		}
		total += affected
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return int32(total), nil
}

// ffiCryptoSeal encrypts with the store's AES-256-GCM key. The "enc1:" prefix
// and the empty-value passthrough keep databases written by older releases
// readable.
func ffiCryptoSeal(_ *flickrt.Fiber, storeVal, plainVal flickrt.Value) (flickrt.Value, error) {
	store, ok := lookupStore(storeVal)
	if !ok {
		return nil, errors.New("cathedral: unknown store handle")
	}
	stored, err := store.encryptValue(flickrt.AsString(plainVal))
	if err != nil {
		return nil, err
	}
	return stored, nil
}

// ffiCryptoUnseal decrypts one "enc1:" value; plain text is returned as it is.
func ffiCryptoUnseal(_ *flickrt.Fiber, storeVal, storedVal flickrt.Value) (flickrt.Value, error) {
	raw := flickrt.AsString(storedVal)
	if !strings.HasPrefix(raw, "enc1:") {
		return raw, nil
	}
	store, ok := lookupStore(storeVal)
	if !ok {
		return nil, errors.New("cathedral: unknown store handle")
	}
	if len(store.masterKey) != 32 {
		return nil, errors.New("master key is missing")
	}
	plain, ok := decryptCiphertext(store.masterKey, strings.TrimPrefix(raw, "enc1:"))
	if !ok {
		return nil, errors.New("secret cannot be decrypted")
	}
	return plain, nil
}

func decryptCiphertext(key []byte, encoded string) (string, bool) {
	raw, err := base64.RawStdEncoding.DecodeString(encoded)
	if err != nil {
		return "", false
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", false
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil || len(raw) < gcm.NonceSize() {
		return "", false
	}
	nonce, ciphertext := raw[:gcm.NonceSize()], raw[gcm.NonceSize():]
	plain, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return "", false
	}
	return string(plain), true
}

// ffiGzipB64Encode compresses and base64url-encodes without padding, the body
// of a `cath1_` bundle.
func ffiGzipB64Encode(_ *flickrt.Fiber, textVal flickrt.Value) (flickrt.Value, error) {
	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	if _, err := writer.Write([]byte(flickrt.AsString(textVal))); err != nil {
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return base64.RawURLEncoding.EncodeToString(compressed.Bytes()), nil
}

// maxGzipB64DecodeBytes caps the decompressed `cath1_` bundle size so a small
// zip bomb cannot exhaust daemon memory.
const maxGzipB64DecodeBytes = 64 << 20

// ffiGzipB64Decode reverses ffiGzipB64Encode; the `cath1_` prefix is Flick's.
func ffiGzipB64Decode(_ *flickrt.Fiber, textVal flickrt.Value) (flickrt.Value, error) {
	compressed, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(flickrt.AsString(textVal)))
	if err != nil {
		return nil, errors.New("invalid base64url")
	}
	reader, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return nil, errors.New("invalid gzip stream")
	}
	defer reader.Close()
	out, err := io.ReadAll(io.LimitReader(reader, maxGzipB64DecodeBytes+1))
	if err != nil {
		return nil, errors.New("invalid gzip stream")
	}
	if len(out) > maxGzipB64DecodeBytes {
		return nil, fmt.Errorf("decompressed bundle exceeds %d byte limit", maxGzipB64DecodeBytes)
	}
	return string(out), nil
}
