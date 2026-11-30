package ingest

import (
	"strings"
)

// fileTypes maps the media types the SDK produces to stored extensions.
// Anything else is stored as opaque binary.
var fileTypes = map[string]string{
	"video/webm":       ".webm",
	"video/mp4":        ".mp4",
	"video/x-matroska": ".mkv",
	"audio/webm":       ".webm",
	"application/json": ".json",
	"text/html":        ".html",
}

const fallbackType = "application/octet-stream"

// normalizeType returns the bare media type (codecs and other parameters
// dropped) and the extension to store it under. Unknown types become
// application/octet-stream with a ".bin" extension.
//
// Parameters are cut off rather than parsed: browsers report MediaRecorder
// types such as "video/webm;codecs=vp9,opus", whose unquoted comma
// mime.ParseMediaType rejects.
func normalizeType(contentType string) (mediaType, ext string) {
	mt, _, _ := strings.Cut(contentType, ";")
	mt = strings.ToLower(strings.TrimSpace(mt))
	if ext, ok := fileTypes[mt]; ok {
		return mt, ext
	}
	return fallbackType, ".bin"
}
