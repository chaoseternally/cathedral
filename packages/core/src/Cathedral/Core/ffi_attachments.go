package main

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"flick.app/flickrt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// ============================================================================
// Image attachment file primitives.
//
// Flick owns session ownership, ids, names and storage paths. This boundary
// decodes the base64 data URL, validates the real image signature and the
// 10 MiB per-file limit, then writes owner-only files.
// ============================================================================

const maxAttachmentBytes = 10 << 20

// maxTextAttachmentBytes is the hard cap for a single pasted text attachment.
// A larger paste is rejected instead of being truncated.
const maxTextAttachmentBytes = 2 << 20

func sniffImageMIME(data []byte) string {
	switch {
	case len(data) >= 8 && string(data[:8]) == "\x89PNG\r\n\x1a\n":
		return "image/png"
	case len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff:
		return "image/jpeg"
	case len(data) >= 6 && (string(data[:6]) == "GIF87a" || string(data[:6]) == "GIF89a"):
		return "image/gif"
	case len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP":
		return "image/webp"
	default:
		return ""
	}
}

func imageExtension(mime string) string {
	switch mime {
	case "image/png":
		return ".png"
	case "image/jpeg":
		return ".jpg"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	default:
		return ""
	}
}

func decodeImageDataURL(raw string) (string, []byte, error) {
	text := strings.TrimSpace(raw)
	if !strings.HasPrefix(text, "data:") {
		return "", nil, errors.New("bad_request: image data URL is required")
	}
	comma := strings.Index(text, ",")
	if comma == -1 {
		return "", nil, errors.New("bad_request: image data URL is invalid")
	}
	header := text[len("data:"):comma]
	payload := text[comma+1:]
	if !strings.HasSuffix(header, ";base64") {
		return "", nil, errors.New("bad_request: image data URL must be base64")
	}
	declared := strings.TrimSuffix(header, ";base64")
	data, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		data, err = base64.RawStdEncoding.DecodeString(payload)
	}
	if err != nil {
		return "", nil, errors.New("bad_request: image data URL is not valid base64")
	}
	if len(data) == 0 {
		return "", nil, errors.New("bad_request: image is empty")
	}
	return strings.ToLower(strings.TrimSpace(declared)), data, nil
}

func validateImage(data []byte, declared string) (string, error) {
	if len(data) > maxAttachmentBytes {
		return "", fmt.Errorf("bad_request: image exceeds the 10 MiB limit")
	}
	detected := sniffImageMIME(data)
	if detected == "" {
		return "", errors.New("bad_request: unsupported image format (GIF, JPEG, PNG or WebP only)")
	}
	if declared != detected {
		return "", fmt.Errorf("bad_request: image content is %s, not %s", detected, declared)
	}
	return detected, nil
}

func writeOwnerFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}

// ffiWriteAttachmentFile validates both images before writing anything, so a
// bad thumbnail never leaves a half-uploaded attachment behind.
func ffiWriteAttachmentFile(_ *flickrt.Fiber, pathVal, mimeVal, dataVal, thumbnailVal, thumbBaseVal flickrt.Value) flickrt.Value {
	path := strings.TrimSpace(flickrt.AsString(pathVal))
	declared := strings.ToLower(strings.TrimSpace(flickrt.AsString(mimeVal)))
	thumbnailBase := strings.TrimSpace(flickrt.AsString(thumbBaseVal))
	if path == "" {
		return flickrt.Err("bad_request: attachment path is required")
	}
	dataMIME, data, err := decodeImageDataURL(flickrt.AsString(dataVal))
	if err != nil {
		return flickrt.Err(err.Error())
	}
	if dataMIME != "" && dataMIME != declared {
		return flickrt.Err("bad_request: image data URL MIME does not match the request")
	}
	_, err = validateImage(data, declared)
	if err != nil {
		return flickrt.Err(err.Error())
	}

	thumbBytes := []byte(nil)
	thumbDetected := ""
	if thumbnailBase != "" {
		thumbMIME, thumb, thumbErr := decodeImageDataURL(flickrt.AsString(thumbnailVal))
		_ = thumbMIME
		if thumbErr != nil {
			return flickrt.Err(thumbErr.Error())
		}
		thumbDetected, thumbErr = validateImage(thumb, thumbMIME)
		if thumbErr != nil {
			return flickrt.Err("bad_request: thumbnail: " + thumbErr.Error())
		}
		thumbBytes = thumb
		thumbnailBase += imageExtension(thumbDetected)
	}

	if err := writeOwnerFile(path, data); err != nil {
		return flickrt.Err("attachment write failed: " + err.Error())
	}
	if len(thumbBytes) > 0 {
		if err := writeOwnerFile(thumbnailBase, thumbBytes); err != nil {
			_ = os.Remove(path)
			return flickrt.Err("attachment thumbnail write failed: " + err.Error())
		}
	}
	return flickrt.Ok(flatRecord(
		[]string{"size", "thumbnail_path"},
		[]flickrt.Value{int32(len(data)), thumbnailBase},
	))
}

// decodeTextPayload turns either raw UTF-8 text or a text/plain data URL into
// bytes. Raw content wins because the composer sends it that way; the data URL
// form exists for clients that already hold base64.
func decodeTextPayload(content, dataURL string) ([]byte, error) {
	if content != "" {
		return []byte(content), nil
	}
	text := strings.TrimSpace(dataURL)
	if text == "" {
		return nil, errors.New("bad_request: text attachment content is required")
	}
	declared, data, err := decodeImageDataURL(text)
	if err != nil {
		return nil, err
	}
	if declared != "" && declared != "text/plain" {
		return nil, errors.New("bad_request: text attachment data URL must be text/plain")
	}
	return data, nil
}

// validateTextBytes rejects binary payloads before anything is written: NUL
// bytes, invalid UTF-8 and a high ratio of control characters cannot be text a
// model should read. Nothing is truncated or normalized.
func validateTextBytes(data []byte) error {
	if len(data) == 0 {
		return errors.New("bad_request: text attachment is empty")
	}
	if len(data) > maxTextAttachmentBytes {
		return errors.New("bad_request: text attachment exceeds the 2 MiB limit")
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return errors.New("bad_request: text attachment contains binary data (NUL bytes)")
	}
	if !utf8.Valid(data) {
		return errors.New("bad_request: text attachment is not valid UTF-8")
	}
	controls := 0
	for _, b := range data {
		if b < 0x20 && b != '\t' && b != '\n' && b != '\r' {
			controls++
		}
	}
	if controls >= 8 && controls*20 > len(data) {
		return errors.New("bad_request: text attachment contains binary control bytes")
	}
	return nil
}

// countLines follows the editor convention: a trailing newline still opens one
// more (empty) line.
func countLines(data []byte) int {
	if len(data) == 0 {
		return 0
	}
	return bytes.Count(data, []byte("\n")) + 1
}

// ffiWriteTextAttachmentFile stores one pasted text attachment. The bytes are
// written verbatim (line endings included); the result carries the stored size
// and line count so Flick can persist the same numbers the composer showed.
func ffiWriteTextAttachmentFile(_ *flickrt.Fiber, pathVal, contentVal, dataURLVal flickrt.Value) flickrt.Value {
	path := strings.TrimSpace(flickrt.AsString(pathVal))
	if path == "" {
		return flickrt.Err("bad_request: attachment path is required")
	}
	data, err := decodeTextPayload(flickrt.AsString(contentVal), flickrt.AsString(dataURLVal))
	if err != nil {
		return flickrt.Err(err.Error())
	}
	if err := validateTextBytes(data); err != nil {
		return flickrt.Err(err.Error())
	}
	if err := writeOwnerFile(path, data); err != nil {
		return flickrt.Err("attachment write failed: " + err.Error())
	}
	return flickrt.Ok(flatRecord(
		[]string{"size", "line_count"},
		[]flickrt.Value{int32(len(data)), int32(countLines(data))},
	))
}

// ffiFileExists reports whether a stored attachment file is still on disk. The
// transport streams the file itself; this only lets a request answer 404 before
// it asks the platform for a file that is gone.
func ffiFileExists(_ *flickrt.Fiber, pathVal flickrt.Value) flickrt.Value {
	path := strings.TrimSpace(flickrt.AsString(pathVal))
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	if err != nil {
		return false
	}
	return !info.IsDir()
}

func ffiCopyAttachmentFile(_ *flickrt.Fiber, srcVal, dstVal flickrt.Value) flickrt.Value {
	src := strings.TrimSpace(flickrt.AsString(srcVal))
	dst := strings.TrimSpace(flickrt.AsString(dstVal))
	if src == "" || dst == "" {
		return flickrt.Err("attachment copy paths are required")
	}
	in, err := os.Open(src)
	if err != nil {
		if os.IsNotExist(err) {
			return flickrt.Err("not_found: attachment file is missing")
		}
		return flickrt.Err("attachment copy failed: " + err.Error())
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return flickrt.Err("attachment copy failed: " + err.Error())
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return flickrt.Err("attachment copy failed: " + err.Error())
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return flickrt.Err("attachment copy failed: " + err.Error())
	}
	if err := out.Close(); err != nil {
		return flickrt.Err("attachment copy failed: " + err.Error())
	}
	return flickrt.Ok(flickrt.Unit)
}

func ffiDeleteAttachmentFile(_ *flickrt.Fiber, pathVal flickrt.Value) flickrt.Value {
	path := strings.TrimSpace(flickrt.AsString(pathVal))
	if path == "" {
		return flickrt.Ok(flickrt.Unit)
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return flickrt.Err("attachment cleanup failed: " + err.Error())
	}
	return flickrt.Ok(flickrt.Unit)
}

func ffiRemoveAttachmentDir(_ *flickrt.Fiber, pathVal flickrt.Value) flickrt.Value {
	path := strings.TrimSpace(flickrt.AsString(pathVal))
	if path == "" {
		return flickrt.Ok(flickrt.Unit)
	}
	if err := os.RemoveAll(path); err != nil {
		return flickrt.Err("attachment cleanup failed: " + err.Error())
	}
	return flickrt.Ok(flickrt.Unit)
}
