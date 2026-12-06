package main

import (
	"encoding/base64"
	"errors"
	"fmt"
	"flick.app/flickrt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// ============================================================================
// Image attachment file primitives.
//
// Flick owns session ownership, ids, names and storage paths. This boundary
// decodes the base64 data URL, validates the real image signature and the
// 10 MiB per-file limit, then writes owner-only files.
// ============================================================================

const maxAttachmentBytes = 10 << 20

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

func ffiReadAttachmentFile(_ *flickrt.Fiber, pathVal flickrt.Value) flickrt.Value {
	path := strings.TrimSpace(flickrt.AsString(pathVal))
	if path == "" {
		return flickrt.Err("not_found: attachment file is missing")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return flickrt.Err("not_found: attachment file is missing")
		}
		return flickrt.Err("attachment read failed: " + err.Error())
	}
	return flickrt.Ok(string(data))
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
