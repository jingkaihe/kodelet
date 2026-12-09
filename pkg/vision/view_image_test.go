package vision

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMakeViewImageResultUsesDecodedImageFormat(t *testing.T) {
	tempDir := t.TempDir()
	imagePath := filepath.Join(tempDir, "wrong-extension.jpg")

	img := image.NewRGBA(image.Rect(0, 0, 4, 3))
	for y := 0; y < 3; y++ {
		for x := 0; x < 4; x++ {
			img.Set(x, y, color.RGBA{R: 10, G: 20, B: 30, A: 255})
		}
	}

	file, err := os.Create(imagePath)
	require.NoError(t, err)
	require.NoError(t, png.Encode(file, img))
	require.NoError(t, file.Close())

	result, err := MakeViewImageResult(imagePath, "", "gpt-5", "openai")
	require.NoError(t, err)
	assert.Equal(t, "image/png", result.MimeType)
	assert.Contains(t, result.ImageURL, "data:image/png;base64,")
}

func TestMakeViewImageResultBytes(t *testing.T) {
	var buffer bytes.Buffer
	require.NoError(t, png.Encode(&buffer, image.NewRGBA(image.Rect(0, 0, 2304, 100))))
	data := buffer.Bytes()
	result, err := MakeViewImageResultBytes(data, "art_image", "", "gpt-5.5", "openai")
	require.NoError(t, err)
	assert.Equal(t, "art_image", result.Path)
	assert.Equal(t, ViewImageMaxWidth, result.Width)
	assert.Contains(t, result.ImageURL, "data:image/png;base64,")
	original, err := MakeViewImageResultBytes(data, "art_image", "original", "gpt-5.5", "openai")
	require.NoError(t, err)
	assert.Equal(t, 2304, original.Width)

	// A local screenshot larger than the old 5 MiB input limit is still resized.
	path := filepath.Join(t.TempDir(), "screenshot.png")
	require.NoError(t, os.WriteFile(path, data, 0o600))
	require.NoError(t, os.Truncate(path, 6<<20))
	large, err := MakeViewImageResult(path, "", "gpt-5.5", "openai")
	require.NoError(t, err)
	assert.Equal(t, ViewImageMaxWidth, large.Width)
	_, err = MakeViewImageResultBytes(make([]byte, MaxImageInputBytes+1), "art_large", "", "gpt-5.5", "openai")
	require.ErrorContains(t, err, "too large")
	_, err = MakeViewImageResultBytes(data, "art_image", "original", "gpt-5", "openai")
	require.ErrorContains(t, err, "compatible models")
	_, err = MakeViewImageResultBytes([]byte("not an image"), "art_image", "", "gpt-5.5", "openai")
	require.ErrorContains(t, err, "unsupported image")

	// Reject a valid oversized header before allocating its decoded pixel buffer.
	huge := append([]byte(nil), data...)
	binary.BigEndian.PutUint32(huge[16:20], 100_000)
	binary.BigEndian.PutUint32(huge[20:24], 100_000)
	binary.BigEndian.PutUint32(huge[29:33], crc32.ChecksumIEEE(huge[12:29]))
	_, err = MakeViewImageResultBytes(huge, "art_huge", "", "gpt-5.5", "openai")
	require.ErrorContains(t, err, "pixel limit")
}

func TestMakeViewImageResultBytesFitsAnthropicPayload(t *testing.T) {
	const payloadLimit = 10_000_000
	for _, tt := range []struct {
		name, model, detail string
		width, height       int
		sixteenBit          bool
	}{
		{"16-bit image within default dimensions", "claude-sonnet-4-6", "", 2048, 768, true},
		{"original detail exceeds byte limit", "claude-opus-4-8", "original", 2048, 2048, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var img image.Image
			var pixels []byte
			if tt.sixteenBit {
				value := image.NewNRGBA64(image.Rect(0, 0, tt.width, tt.height))
				img, pixels = value, value.Pix
			} else {
				value := image.NewNRGBA(image.Rect(0, 0, tt.width, tt.height))
				img, pixels = value, value.Pix
			}
			_, err := rand.New(rand.NewSource(1)).Read(pixels)
			require.NoError(t, err)
			clear(pixels[:8]) // Keep the first pixel transparent through encoding/resizing.
			var buffer bytes.Buffer
			require.NoError(t, png.Encode(&buffer, img))
			data := buffer.Bytes()
			before := sha256.Sum256(data)
			require.LessOrEqual(t, len(data), MaxImageInputBytes)
			require.Greater(t, base64.StdEncoding.EncodedLen(len(data)), payloadLimit)

			result, err := MakeViewImageResultBytes(data, "art_large", tt.detail, tt.model, "anthropic")
			require.NoError(t, err)
			encoded := strings.TrimPrefix(result.ImageURL, "data:image/png;base64,")
			assert.LessOrEqual(t, len(encoded), payloadLimit)
			processed, err := base64.StdEncoding.DecodeString(encoded)
			require.NoError(t, err)
			decoded, format, err := image.Decode(bytes.NewReader(processed))
			require.NoError(t, err)
			assert.Equal(t, "png", format)
			assert.Equal(t, "image/png", result.MimeType)
			assert.Equal(t, tt.detail, result.Detail)
			assert.Equal(t, result.Width, decoded.Bounds().Dx())
			assert.Equal(t, result.Height, decoded.Bounds().Dy())
			_, _, _, alpha := decoded.At(0, 0).RGBA()
			assert.Zero(t, alpha, "the model copy must preserve transparency")
			assert.Equal(t, before, sha256.Sum256(data), "the original artifact bytes must not change")
			if tt.sixteenBit {
				assert.Equal(t, tt.width, result.Width, "re-encoding should suffice without downscaling")
				assert.Equal(t, tt.height, result.Height)
			} else {
				assert.Less(t, result.Width, tt.width)
				assert.Less(t, result.Height, tt.height)
				assert.Equal(t, result.Width, result.Height, "resizing must preserve the aspect ratio")
			}

			// The Anthropic budget must not reduce original-detail images for other providers.
			other, err := MakeViewImageResultBytes(data, "art_large", "original", "gpt-5.5", "openai")
			require.NoError(t, err)
			assert.Equal(t, tt.width, other.Width)
			assert.Equal(t, tt.height, other.Height)
			assert.True(t, strings.TrimPrefix(other.ImageURL, "data:image/png;base64,") == base64.StdEncoding.EncodeToString(data))
		})
	}

	t.Run("padding is removed without changing pixels", func(t *testing.T) {
		img := testVisionImage(3, 2)
		var buffer bytes.Buffer
		require.NoError(t, png.Encode(&buffer, img))
		data := buffer.Bytes()
		original, err := MakeViewImageResultBytes(data, "art_small", "", "claude-sonnet-4-6", "anthropic")
		require.NoError(t, err)
		assert.Equal(t, "data:image/png;base64,"+base64.StdEncoding.EncodeToString(data), original.ImageURL)

		padded := append(bytes.Clone(data), make([]byte, payloadLimit)...)
		result, err := MakeViewImageResultBytes(padded, "art_padded", "", "claude-sonnet-4-6", "anthropic")
		require.NoError(t, err)
		encoded := strings.TrimPrefix(result.ImageURL, "data:image/png;base64,")
		assert.LessOrEqual(t, len(encoded), payloadLimit)
		processed, err := base64.StdEncoding.DecodeString(encoded)
		require.NoError(t, err)
		decoded, _, err := image.Decode(bytes.NewReader(processed))
		require.NoError(t, err)
		assert.Equal(t, img.Bounds(), decoded.Bounds())
		for y := 0; y < 2; y++ {
			for x := 0; x < 3; x++ {
				assert.Equal(t, color.NRGBAModel.Convert(img.At(x, y)), color.NRGBAModel.Convert(decoded.At(x, y)))
			}
		}
	})
}

func TestSupportsViewImageOriginalDetail(t *testing.T) {
	for _, model := range []string{
		"gpt-6.2-astra",
		"gpt-6.2-sol",
		"gpt-6.1-terra",
		"gpt-6.1-sol",
		"gpt-6-astra",
		"gpt-6-sol",
		"gpt-6-luna",
		"gpt-5.6-sol",
		"gpt-5.6-terra",
		"gpt-5.6-luna",
		"gpt-5.5-pro",
		"gpt-5.5",
		"gpt-5.4-pro",
		"gpt-5.4",
		"gpt-5.4-mini",
		"gpt-5.3-codex",
		"claude-fable-5-2",
		"claude-mythos-5-2",
		"claude-sonnet-5-5",
		"claude-fable-5-1",
		"claude-fable-5",
		"claude-mythos-5",
		"claude-opus-5-5",
		"claude-opus-5",
		"claude-opus-4-8",
		"claude-opus-4-7",
		"claude-sonnet-5",
	} {
		t.Run(model, func(t *testing.T) {
			assert.True(t, SupportsViewImageOriginalDetail(model))
		})
	}

	for _, model := range []string{
		"gpt-5",
		"gpt-5.4-nano",
		"claude-sonnet-4-6",
	} {
		t.Run(model, func(t *testing.T) {
			assert.False(t, SupportsViewImageOriginalDetail(model))
		})
	}
}

func TestVisionSupportAndDetailHelpers(t *testing.T) {
	assert.True(t, SupportsImageInputs("any", "model"))
	assert.True(t, SupportsViewImageOriginalDetail(" GPT-5.6-SOL "))
	assert.False(t, SupportsViewImageOriginalDetail("gpt-5"))

	detail, err := NormalizeViewImageDetail("", "gpt-5")
	require.NoError(t, err)
	assert.Empty(t, detail)

	detail, err = NormalizeViewImageDetail(" original ", "gpt-5.5")
	require.NoError(t, err)
	assert.Equal(t, "original", detail)

	detail, err = NormalizeViewImageDetail("original", "claude-opus-4-8")
	require.NoError(t, err)
	assert.Equal(t, "original", detail)

	_, err = NormalizeViewImageDetail("full", "gpt-5.5")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "only supports `original`")

	_, err = NormalizeViewImageDetail("original", "gpt-5")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "compatible models")

	assert.Equal(t, "data:image/png;base64,abc", dataURLFromBase64Payload("image/png", "abc"))
	assert.Equal(t, 3, maxInt(2, 3))
	assert.Equal(t, 4, maxInt(4, 1))
}

func TestMakeViewImageResultValidationErrors(t *testing.T) {
	dir := t.TempDir()

	_, err := MakeViewImageResult("   ", "", "gpt-5", "openai")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unable to locate image")

	_, err = MakeViewImageResult(filepath.Join(dir, "missing.png"), "", "gpt-5", "openai")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unable to locate image")

	_, err = MakeViewImageResult(dir, "", "gpt-5", "openai")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "is not a file")

	largePath := filepath.Join(dir, "large.png")
	require.NoError(t, os.WriteFile(largePath, nil, 0o600))
	require.NoError(t, os.Truncate(largePath, MaxImageInputBytes+1))
	_, err = MakeViewImageResult(largePath, "", "gpt-5", "openai")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "image file too large")

	textPath := filepath.Join(dir, "not-image.txt")
	require.NoError(t, os.WriteFile(textPath, []byte("hello"), 0o644))
	_, err = MakeViewImageResult("file://"+textPath, "", "gpt-5", "openai")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported image")
}

func TestMakeViewImageResultResizesAndPreservesOriginalWhenRequested(t *testing.T) {
	dir := t.TempDir()
	imagePath := filepath.Join(dir, "wide.png")
	writeVisionPNG(t, imagePath, ViewImageMaxWidth+256, 100)

	resized, err := MakeViewImageResult(imagePath, "", "gpt-5.5", "openai")
	require.NoError(t, err)
	assert.Equal(t, ViewImageMaxWidth, resized.Width)
	assert.Less(t, resized.Height, 100)
	assert.Equal(t, "image/png", resized.MimeType)
	assert.Contains(t, resized.Assistant, "Viewed image")

	original, err := MakeViewImageResult(imagePath, "original", "gpt-5.5", "openai")
	require.NoError(t, err)
	assert.Equal(t, ViewImageMaxWidth+256, original.Width)
	assert.Equal(t, 100, original.Height)
	assert.Equal(t, "original", original.Detail)
}

func TestMakeViewImageResultBoundsOversizedOriginalDetail(t *testing.T) {
	dir := t.TempDir()
	imagePath := filepath.Join(dir, "oversized-original.png")
	writeVisionPNG(t, imagePath, viewImageOriginalMaxDimension+401, 100)

	result, err := MakeViewImageResult(imagePath, "original", "gpt-5.5", "openai")
	require.NoError(t, err)
	assert.Equal(t, viewImageOriginalMaxDimension, result.Width)
	assert.Equal(t, 94, result.Height)
	assert.Equal(t, "original", result.Detail)
}

func TestViewImageOutputDimensionsForLimits(t *testing.T) {
	tests := []struct {
		name           string
		width          int
		height         int
		expectedWidth  int
		expectedHeight int
	}{
		{name: "within limits", width: 2304, height: 864, expectedWidth: 2304, expectedHeight: 864},
		{name: "maximum dimension", width: 6401, height: 100, expectedWidth: 6000, expectedHeight: 94},
		{name: "patch budget", width: 3201, height: 3201, expectedWidth: 3200, expectedHeight: 3200},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			width, height := viewImageOutputDimensionsForLimits(
				tt.width,
				tt.height,
				viewImageOriginalMaxDimension,
				viewImageOriginalMaxPatches,
			)
			assert.Equal(t, tt.expectedWidth, width)
			assert.Equal(t, tt.expectedHeight, height)
			assert.True(t, viewImageDimensionsFit(width, height, viewImageOriginalMaxDimension, viewImageOriginalMaxPatches))
		})
	}
}

func TestMetadataFromResult(t *testing.T) {
	assert.Nil(t, MetadataFromResult(nil))

	metadata := MetadataFromResult(&Result{Path: "/tmp/a.png", MimeType: "image/png", Width: 4, Height: 5, Detail: "original"})
	require.NotNil(t, metadata)
	assert.Equal(t, "/tmp/a.png", metadata.Path)
	assert.Equal(t, "image/png", metadata.MimeType)
	assert.Equal(t, "original", metadata.Detail)
	assert.Equal(t, 4, metadata.ImageSize.Width)
	assert.Equal(t, 5, metadata.ImageSize.Height)
}

func TestMimeAndEncodingHelpers(t *testing.T) {
	for _, tt := range []struct {
		format string
		mime   string
	}{
		{format: "jpeg", mime: "image/jpeg"},
		{format: "jpg", mime: "image/jpeg"},
		{format: "png", mime: "image/png"},
		{format: "gif", mime: "image/gif"},
		{format: "webp", mime: "image/webp"},
	} {
		got, err := mimeTypeForDecodedImage(tt.format)
		require.NoError(t, err)
		assert.Equal(t, tt.mime, got)
	}
	_, err := mimeTypeForDecodedImage("bmp")
	require.Error(t, err)

	for _, mimeType := range []string{"image/jpeg", "image/png", "image/gif", "image/webp", "image/unknown"} {
		encoded, outMime, err := encodeImageBytes(testVisionImage(2, 2), mimeType)
		require.NoError(t, err)
		assert.NotEmpty(t, encoded)
		if mimeType == "image/webp" || mimeType == "image/unknown" {
			assert.Equal(t, "image/png", outMime)
		} else {
			assert.Equal(t, mimeType, outMime)
		}
	}

	mediaType, err := base64ImageSourceMediaType(" IMAGE/PNG ")
	require.NoError(t, err)
	assert.Equal(t, "image/png", mediaType)
	_, err = base64ImageSourceMediaType("image/svg+xml")
	require.Error(t, err)
}

func TestMakeViewImageResultSupportsJPEGAndGIF(t *testing.T) {
	dir := t.TempDir()
	jpegPath := filepath.Join(dir, "photo.jpeg")
	gifPath := filepath.Join(dir, "anim.gif")

	var jpegBuf bytes.Buffer
	require.NoError(t, jpeg.Encode(&jpegBuf, testVisionImage(3, 2), nil))
	require.NoError(t, os.WriteFile(jpegPath, jpegBuf.Bytes(), 0o644))

	gifFile, err := os.Create(gifPath)
	require.NoError(t, err)
	require.NoError(t, gif.Encode(gifFile, testVisionImage(2, 3), nil))
	require.NoError(t, gifFile.Close())

	jpegResult, err := MakeViewImageResult(jpegPath, "", "gpt-5", "openai")
	require.NoError(t, err)
	assert.Equal(t, "image/jpeg", jpegResult.MimeType)
	assert.Equal(t, 3, jpegResult.Width)
	assert.Equal(t, 2, jpegResult.Height)

	gifResult, err := MakeViewImageResult(gifPath, "", "gpt-5", "openai")
	require.NoError(t, err)
	assert.Equal(t, "image/gif", gifResult.MimeType)
	assert.Equal(t, 2, gifResult.Width)
	assert.Equal(t, 3, gifResult.Height)

	// Gemini does not accept GIF, so it gets the first frame as PNG.
	geminiResult, err := MakeViewImageResult(gifPath, "", "gemini-3.8-flash", "google")
	require.NoError(t, err)
	assert.Equal(t, "image/png", geminiResult.MimeType)
	assert.Contains(t, geminiResult.Assistant, "(2x3, image/png)")
	encoded, ok := strings.CutPrefix(geminiResult.ImageURL, "data:image/png;base64,")
	require.True(t, ok)
	data, err := base64.StdEncoding.DecodeString(encoded)
	require.NoError(t, err)
	decoded, err := png.Decode(bytes.NewReader(data))
	require.NoError(t, err)
	assert.Equal(t, image.Rect(0, 0, 2, 3), decoded.Bounds())
}

func writeVisionPNG(t *testing.T, path string, width, height int) {
	t.Helper()

	file, err := os.Create(path)
	require.NoError(t, err)
	defer file.Close()
	require.NoError(t, png.Encode(file, testVisionImage(width, height)))
}

func testVisionImage(width, height int) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x % 255), G: uint8(y % 255), B: 30, A: 255})
		}
	}
	return img
}
