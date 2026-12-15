package main

import (
	"bytes"
	"compress/gzip"
	"crypto/aes"
	"crypto/cipher"
	"database/sql"
	"encoding/base64"
	"flick.app/flickrt"
	"fmt"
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
func ffiDBQuery(_ *flickrt.Fiber, storeVal, sqlVal, paramsVal flickrt.Value) flickrt.Value {
	store, ok := lookupStore(storeVal)
	if !ok {
		return flickrt.Err("cathedral: unknown store handle")
	}
	rows, err := store.db.Query(flickrt.AsString(sqlVal), sqlParamsFromValue(paramsVal)...)
	if err != nil {
		return flickrt.Err(err.Error())
	}
	result, err := scanRows(rows)
	if err != nil {
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(result)
}

// ffiDBExec runs INSERT/UPDATE/DELETE/DDL and reports affected rows.
func ffiDBExec(_ *flickrt.Fiber, storeVal, sqlVal, paramsVal flickrt.Value) flickrt.Value {
	store, ok := lookupStore(storeVal)
	if !ok {
		return flickrt.Err("cathedral: unknown store handle")
	}
	result, err := store.db.Exec(flickrt.AsString(sqlVal), sqlParamsFromValue(paramsVal)...)
	if err != nil {
		return flickrt.Err(err.Error())
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(int32(affected))
}

// ffiDBExecBatch runs the statements in one transaction; any failure rolls the
// whole batch back, so a migration never leaves half a schema behind.
func ffiDBExecBatch(_ *flickrt.Fiber, storeVal, statementsVal flickrt.Value) flickrt.Value {
	store, ok := lookupStore(storeVal)
	if !ok {
		return flickrt.Err("cathedral: unknown store handle")
	}
	db := store.db
	tx, err := db.Begin()
	if err != nil {
		return flickrt.Err(err.Error())
	}
	defer func() { _ = tx.Rollback() }()
	total := int64(0)
	for _, item := range valuesFromList(statementsVal) {
		rec := flickrt.AsRecord(item)
		result, err := tx.Exec(flickrt.FieldString(rec.Get("sql")), sqlParamsFromValue(rec.Get("params"))...)
		if err != nil {
			return flickrt.Err(err.Error())
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return flickrt.Err(err.Error())
		}
		total += affected
	}
	if err := tx.Commit(); err != nil {
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(int32(total))
}

// ffiCryptoSeal encrypts with the store's AES-256-GCM key. The "enc1:" prefix
// and the empty-value passthrough keep databases written by older releases
// readable.
func ffiCryptoSeal(_ *flickrt.Fiber, storeVal, plainVal flickrt.Value) flickrt.Value {
	store, ok := lookupStore(storeVal)
	if !ok {
		return flickrt.Err("cathedral: unknown store handle")
	}
	stored, err := store.encryptValue(flickrt.AsString(plainVal))
	if err != nil {
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(stored)
}

// ffiCryptoUnseal decrypts one "enc1:" value; plain text is returned as it is.
func ffiCryptoUnseal(_ *flickrt.Fiber, storeVal, storedVal flickrt.Value) flickrt.Value {
	raw := flickrt.AsString(storedVal)
	if !strings.HasPrefix(raw, "enc1:") {
		return flickrt.Ok(raw)
	}
	store, ok := lookupStore(storeVal)
	if !ok {
		return flickrt.Err("cathedral: unknown store handle")
	}
	if len(store.masterKey) != 32 {
		return flickrt.Err("master key is missing")
	}
	plain, ok := decryptCiphertext(store.masterKey, strings.TrimPrefix(raw, "enc1:"))
	if !ok {
		return flickrt.Err("secret cannot be decrypted")
	}
	return flickrt.Ok(plain)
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
func ffiGzipB64Encode(_ *flickrt.Fiber, textVal flickrt.Value) flickrt.Value {
	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	if _, err := writer.Write([]byte(flickrt.AsString(textVal))); err != nil {
		return flickrt.Err(err.Error())
	}
	if err := writer.Close(); err != nil {
		return flickrt.Err(err.Error())
	}
	return flickrt.Ok(base64.RawURLEncoding.EncodeToString(compressed.Bytes()))
}

// ffiGzipB64Decode reverses ffiGzipB64Encode; the `cath1_` prefix is Flick's.
func ffiGzipB64Decode(_ *flickrt.Fiber, textVal flickrt.Value) flickrt.Value {
	compressed, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(flickrt.AsString(textVal)))
	if err != nil {
		return flickrt.Err("invalid base64url")
	}
	reader, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return flickrt.Err("invalid gzip stream")
	}
	defer reader.Close()
	var out bytes.Buffer
	if _, err := out.ReadFrom(reader); err != nil {
		return flickrt.Err("invalid gzip stream")
	}
	return flickrt.Ok(out.String())
}
