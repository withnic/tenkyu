package project

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"strings"

	"tenkyu/internal/features/scan"
)

// ImageReasonCode explains why GetImage returned no image (spec 005).
type ImageReasonCode string

const (
	ImageReasonNotFound    ImageReasonCode = "not_found"
	ImageReasonOffline     ImageReasonCode = "offline"
	ImageReasonTooLarge    ImageReasonCode = "too_large"
	ImageReasonUnsupported ImageReasonCode = "unsupported"
)

// ImageData is the GetImage response: a data: URL, or a reason code when the image cannot be shown.
type ImageData struct {
	DataURL    *string          `json:"data_url"`
	ReasonCode *ImageReasonCode `json:"reason_code"`
}

// ImageLocation names an indexed image by its registered root, worktree directory and worktree-relative path.
type ImageLocation struct {
	Root            scan.Root
	WorktreeRelPath string
	RelPath         string
}

// ImageLocator resolves an image ID recorded by the scan to its location.
type ImageLocator interface {
	LocateImage(ctx context.Context, imageID int64) (ImageLocation, bool, error)
}

// ImageFileReader reads an image inside the root boundary up to scan.MaxImageBytes.
type ImageFileReader interface {
	ReadImage(ctx context.Context, loc ImageLocation) (scan.FileReadResult, error)
}

var (
	// ErrImageNotFound reports a missing or boundary-denied image file.
	ErrImageNotFound = errors.New("image not found")
	// ErrImageOffline reports an unreachable root or a broken read session.
	ErrImageOffline = errors.New("image root offline")
)

type imageFormat struct {
	mime       string
	extensions []string
	matches    func(data []byte) bool
}

var (
	pngSignature  = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}
	jpegSignature = []byte{0xff, 0xd8, 0xff}
	gif87a        = []byte("GIF87a")
	gif89a        = []byte("GIF89a")
	riffTag       = []byte("RIFF")
	webpTag       = []byte("WEBP")
)

// webpTagOffset is where "WEBP" follows the RIFF tag and the 4-byte chunk size.
const webpTagOffset = 8

var imageFormats = []imageFormat{
	{mime: "image/png", extensions: []string{".png"}, matches: func(d []byte) bool { return bytes.HasPrefix(d, pngSignature) }},
	{mime: "image/jpeg", extensions: []string{".jpg", ".jpeg"}, matches: func(d []byte) bool { return bytes.HasPrefix(d, jpegSignature) }},
	{mime: "image/gif", extensions: []string{".gif"}, matches: func(d []byte) bool {
		return bytes.HasPrefix(d, gif87a) || bytes.HasPrefix(d, gif89a)
	}},
	{mime: "image/webp", extensions: []string{".webp"}, matches: func(d []byte) bool {
		return bytes.HasPrefix(d, riffTag) && len(d) >= webpTagOffset+len(webpTag) &&
			bytes.Equal(d[webpTagOffset:webpTagOffset+len(webpTag)], webpTag)
	}},
}

// DetectImageMIME returns the MIME type when the leading bytes match the format of relPath's extension.
func DetectImageMIME(relPath string, data []byte) (string, bool) {
	lower := strings.ToLower(relPath)
	for _, format := range imageFormats {
		if !format.matches(data) {
			continue
		}
		for _, ext := range format.extensions {
			if strings.HasSuffix(lower, ext) {
				return format.mime, true
			}
		}
		return "", false
	}
	return "", false
}

// GetImage returns an indexed image as a data: URL; the client sends only the image ID (ADR-014).
func (s *Service) GetImage(ctx context.Context, imageID int64) (ImageData, error) {
	if s == nil || s.imageLocator == nil || s.imageReader == nil {
		return ImageData{}, errors.New("image reader is not initialized")
	}
	if imageID <= 0 {
		return imageFailure(ImageReasonNotFound), nil
	}
	loc, found, err := s.imageLocator.LocateImage(ctx, imageID)
	if err != nil {
		return ImageData{}, err
	}
	if !found {
		return imageFailure(ImageReasonNotFound), nil
	}
	if !scan.IsImageFileName(loc.RelPath) {
		return imageFailure(ImageReasonUnsupported), nil
	}
	if !scan.ValidImageRelPath(loc.RelPath) {
		return imageFailure(ImageReasonNotFound), nil
	}
	res, err := s.imageReader.ReadImage(ctx, loc)
	switch {
	case errors.Is(err, ErrImageOffline):
		return imageFailure(ImageReasonOffline), nil
	case err != nil:
		return imageFailure(ImageReasonNotFound), nil
	}
	if res.Truncated || len(res.Data) > scan.MaxImageBytes {
		return imageFailure(ImageReasonTooLarge), nil
	}
	mime, ok := DetectImageMIME(loc.RelPath, res.Data)
	if !ok {
		return imageFailure(ImageReasonUnsupported), nil
	}
	url := "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(res.Data)
	return ImageData{DataURL: &url}, nil
}

func imageFailure(code ImageReasonCode) ImageData {
	return ImageData{ReasonCode: &code}
}
