package google

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/pkg/errors"
	"google.golang.org/genai"

	"github.com/jingkaihe/kodelet/pkg/llm/base"
	tooltypes "github.com/jingkaihe/kodelet/pkg/types/tools"
	"github.com/jingkaihe/kodelet/pkg/version"
)

// toFunctionDeclarations sends JSON Schema through parametersJsonSchema.
func toFunctionDeclarations(tools []tooltypes.Tool) []*genai.FunctionDeclaration {
	declarations := make([]*genai.FunctionDeclaration, 0, len(tools))
	for _, tool := range tools {
		declarations = append(declarations, &genai.FunctionDeclaration{
			Name:                 tool.Name(),
			Description:          tool.Description(),
			ParametersJsonSchema: toolSchema(tool),
		})
	}
	return declarations
}

func toolSchema(tool tooltypes.Tool) map[string]any {
	// The raw schema may be the tool's own map.
	schema := maps.Clone(tooltypes.JSONSchemaForTool(tool))
	if schema == nil {
		schema = map[string]any{}
	}
	schema["type"] = "object"
	if schema["properties"] == nil {
		delete(schema, "properties")
	}
	return schema
}

// toolCall is a model function call normalized for tool execution.
type toolCall struct {
	id    string
	name  string
	input string
}

func toolCallsFromContent(content *genai.Content) []toolCall {
	if content == nil {
		return nil
	}
	var calls []toolCall
	for _, part := range content.Parts {
		if part == nil || part.FunctionCall == nil {
			continue
		}
		calls = append(calls, toolCall{
			id:    part.FunctionCall.ID,
			name:  part.FunctionCall.Name,
			input: functionCallArguments(part.FunctionCall),
		})
	}
	return calls
}

func functionCallArguments(call *genai.FunctionCall) string {
	if call == nil || len(call.Args) == 0 {
		return "{}"
	}
	raw, err := json.Marshal(call.Args)
	if err != nil {
		return "{}"
	}
	return string(raw)
}

// functionResponsePart uses Gemini's output and error keys and attaches images as response parts.
func functionResponsePart(call toolCall, result tooltypes.ToolResult) *genai.Part {
	text := result.AssistantFacing()
	response := &genai.FunctionResponse{ID: call.id, Name: call.name}
	if rich, ok := result.(tooltypes.MultiModalToolResult); ok {
		for _, part := range rich.ContentParts() {
			if part.Type != tooltypes.ToolResultContentPartTypeImage {
				continue
			}
			blob, err := imageBlobFromDataURL(part.ImageURL)
			if err != nil {
				if notice := base.UndeliveredImageNotice(part); notice != "" {
					text += "\n\n" + withReason(notice, err)
				}
				continue
			}
			response.Parts = append(response.Parts, &genai.FunctionResponsePart{
				InlineData: &genai.FunctionResponseBlob{MIMEType: blob.MIMEType, Data: blob.Data},
			})
		}
	}
	key := "output"
	if result.IsError() {
		key = "error"
	}
	response.Response = map[string]any{key: text}
	return &genai.Part{FunctionResponse: response}
}

// functionResponseText returns the text the model received for a tool result.
func functionResponseText(response *genai.FunctionResponse) string {
	if response == nil {
		return ""
	}
	for _, key := range []string{"output", "error"} {
		if value, ok := response.Response[key]; ok {
			if text, ok := value.(string); ok {
				return text
			}
			raw, err := json.Marshal(value)
			if err == nil {
				return string(raw)
			}
		}
	}
	if len(response.Response) == 0 {
		return ""
	}
	raw, err := json.Marshal(response.Response)
	if err != nil {
		return ""
	}
	return string(raw)
}

func imageBlobFromDataURL(dataURL string) (*genai.Blob, error) {
	mimeType, encoded, err := base.ParseBase64DataURL(dataURL)
	if err != nil {
		return nil, err
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, errors.Wrap(err, "failed to decode image data")
	}
	return imageBlob(mimeType, data)
}

// withReason says why an image was dropped, so the model can choose another way to view it.
func withReason(notice string, err error) string {
	return strings.TrimSuffix(notice, ".") + ": " + err.Error() + "."
}

// undeliveredUserImageNotice explains a dropped user image to the model. Only
// problems with inline data are described: errors from fetching a URL or reading
// a file would reveal the daemon's network and filesystem, so they stay in the log.
func undeliveredUserImageNotice(imagePath string, err error) string {
	kind, label := base.ResolveImageInputPath(imagePath)
	if kind == base.ImageInputDataURL {
		return withReason("An image could not be delivered to the model.", err)
	}
	if parsed, parseErr := url.Parse(label); parseErr == nil && parsed.Host != "" {
		// Query strings often carry signed-URL tokens.
		parsed.User, parsed.RawQuery, parsed.Fragment = nil, "", ""
		label = parsed.String()
	}
	return "Image " + label + " could not be delivered to the model: it could not be loaded, or is not a PNG, JPEG or WebP image."
}

// imageBlob builds inline image data. Gemini does not accept GIF, and a stored
// GIF would be replayed and rejected on every later request.
func imageBlob(mimeType string, data []byte) (*genai.Blob, error) {
	mimeType, err := base.Base64ImageSourceMediaType(mimeType)
	if err != nil {
		return nil, err
	}
	if mimeType == "image/gif" {
		return nil, errors.New("Gemini does not accept GIF images; use PNG, JPEG or WebP")
	}
	return &genai.Blob{MIMEType: mimeType, Data: data}, nil
}

// processImage converts a local file, data URL, or HTTPS URL into inline data.
func processImage(ctx context.Context, imagePath string) (*genai.Part, error) {
	if base.IsInsecureHTTPURL(imagePath) {
		return nil, errors.Errorf("only HTTPS URLs are supported for security: %s", imagePath)
	}
	return base.RouteImageInput(
		imagePath,
		func(imageURL string) (*genai.Part, error) {
			return processImageURL(ctx, imageURL)
		},
		func(dataURL string) (*genai.Part, error) {
			blob, err := imageBlobFromDataURL(dataURL)
			if err != nil {
				return nil, err
			}
			return &genai.Part{InlineData: blob}, nil
		},
		func(filePath string) (*genai.Part, error) {
			mimeType, encoded, err := base.ReadImageFileAsBase64(filePath)
			if err != nil {
				return nil, err
			}
			data, err := base64.StdEncoding.DecodeString(encoded)
			if err != nil {
				return nil, errors.Wrap(err, "failed to decode image data")
			}
			blob, err := imageBlob(mimeType, data)
			if err != nil {
				return nil, err
			}
			return &genai.Part{InlineData: blob}, nil
		},
	)
}

// processImageURL inlines HTTPS images, which Gemini cannot fetch itself.
func processImageURL(ctx context.Context, imageURL string) (*genai.Part, error) {
	if err := base.ValidateHTTPSImageURL(imageURL); err != nil {
		return nil, err
	}
	parsedURL, err := url.Parse(imageURL)
	if err != nil {
		return nil, errors.Wrapf(err, "invalid URL: %s", imageURL)
	}
	originalHost := parsedURL.Hostname()
	client := &http.Client{
		Timeout: 30 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if req.URL.Scheme != "https" || req.URL.Hostname() != originalHost {
				return errors.Errorf("redirect to a different origin is not allowed: %s", req.URL.Redacted())
			}
			if len(via) >= 10 {
				return errors.New("stopped after 10 redirects")
			}
			return nil
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, imageURL, nil)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to create request for URL: %s", imageURL)
	}
	req.Header.Set("User-Agent", fmt.Sprintf("Kodelet/%s", version.Get().Version))
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to fetch image from URL: %s", imageURL)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, errors.Errorf("HTTP %d when fetching image from %s", resp.StatusCode, imageURL)
	}
	mimeType, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil {
		return nil, errors.Wrapf(err, "invalid content type for image URL %s", imageURL)
	}
	if _, err := base.Base64ImageSourceMediaType(mimeType); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, base.MaxImageFileSize+1))
	if err != nil {
		return nil, errors.Wrapf(err, "failed to read image data from URL: %s", imageURL)
	}
	if len(data) > base.MaxImageFileSize {
		return nil, errors.Errorf("image from URL %s exceeds the %d byte limit", imageURL, base.MaxImageFileSize)
	}
	blob, err := imageBlob(mimeType, data)
	if err != nil {
		return nil, err
	}
	return &genai.Part{InlineData: blob}, nil
}
