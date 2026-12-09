package google

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jingkaihe/kodelet/pkg/conversations"
	"github.com/jingkaihe/kodelet/pkg/db/dbtest"
	"github.com/jingkaihe/kodelet/pkg/tools"
	llmtypes "github.com/jingkaihe/kodelet/pkg/types/llm"
)

func liveThread(t *testing.T, dir, platform string) *Thread {
	t.Helper()
	config := llmtypes.Config{
		Provider:         "google",
		Model:            "gemini-4-neon",
		ReasoningEffort:  "low",
		WorkingDirectory: dir,
		Retry:            llmtypes.DefaultRetryConfig,
		Google:           &llmtypes.GoogleConfig{Platform: platform},
	}
	thread, err := NewThread(config)
	require.NoError(t, err)
	thread.SetState(tools.NewBasicState(t.Context(), tools.WithLLMConfig(config)))
	return thread
}

// TestLiveToolLoop exercises real thought signatures, multimodal tool results,
// persistence and compaction on each platform with credentials.
func TestLiveToolLoop(t *testing.T) {
	if os.Getenv("KODELET_GOOGLE_INTEGRATION_TESTS") != "1" {
		t.Skip("set KODELET_GOOGLE_INTEGRATION_TESTS=1 with GOOGLE_CLOUD_PROJECT and Application Default Credentials for Vertex AI, or GEMINI_API_KEY for the Gemini API")
	}
	for platform, credential := range map[string]string{PlatformVertex: "GOOGLE_CLOUD_PROJECT", PlatformGemini: "GEMINI_API_KEY"} {
		t.Run(platform, func(t *testing.T) {
			if os.Getenv(credential) == "" {
				t.Skipf("%s is not set", credential)
			}
			runLiveToolLoop(t, platform)
		})
	}
}

func runLiveToolLoop(t *testing.T, platform string) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("the secret word is pineapple\n"), 0o600))
	img := image.NewRGBA(image.Rect(0, 0, 64, 64))
	for x := 0; x < 64; x++ {
		for y := 0; y < 64; y++ {
			img.Set(x, y, color.RGBA{R: 220, A: 255})
		}
	}
	imagePath := filepath.Join(dir, "square.png")
	file, err := os.Create(imagePath)
	require.NoError(t, err)
	require.NoError(t, png.Encode(file, img))
	require.NoError(t, file.Close())

	store := conversations.NewConversationStore(dbtest.OpenDefault(t))
	thread := liveThread(t, dir, platform)
	thread.Store, thread.Persisted = store, true
	handler := &llmtypes.StringCollectorHandler{Silent: true}

	output, err := thread.SendMessage(t.Context(),
		"Make two bash calls in parallel: `cat "+filepath.Join(dir, "notes.txt")+"` and `echo hello`. Then tell me the secret word and the echo output.",
		handler, llmtypes.MessageOpt{DisableUsageLog: true})
	require.NoError(t, err)
	t.Logf("turn 1: %s", output)
	assert.Contains(t, strings.ToLower(output), "pineapple")
	usage := thread.GetUsage()
	t.Logf("usage after turn 1: in=%d cached=%d out=%d cost=$%.5f ctx=%d/%d",
		usage.InputTokens, usage.CacheReadInputTokens, usage.OutputTokens, usage.TotalCost(), usage.CurrentContextWindow, usage.MaxContextWindow)

	// Reload from SQLite so the next turn replays persisted signatures.
	reloaded := liveThread(t, dir, platform)
	reloaded.ConversationID = thread.ConversationID
	reloaded.Store, reloaded.Persisted = store, true
	require.NoError(t, reloaded.loadConversation(t.Context()))

	// Consecutive user contents: a queued note followed by the next message.
	reloaded.AddUserMessage(t.Context(), "Remember the number 42.")
	output, err = reloaded.SendMessage(t.Context(),
		"Use view_image on "+imagePath+" and tell me its dominant colour, then repeat the number I asked you to remember.",
		handler, llmtypes.MessageOpt{DisableUsageLog: true})
	require.NoError(t, err)
	t.Logf("turn 2: %s", output)
	assert.Contains(t, strings.ToLower(output), "red")
	assert.Contains(t, output, "42")

	require.NoError(t, reloaded.CompactContext(t.Context()))
	output, err = reloaded.SendMessage(t.Context(), "After compaction, what was the secret word?", handler, llmtypes.MessageOpt{DisableUsageLog: true})
	require.NoError(t, err)
	t.Logf("turn 3: %s", output)
	assert.Contains(t, strings.ToLower(output), "pineapple")

	record, err := store.Load(t.Context(), reloaded.ConversationID)
	require.NoError(t, err)
	entries, err := StreamMessages(record.RawMessages, record.ToolResults)
	require.NoError(t, err)
	t.Logf("persisted %d visible entries, %d archived segments", len(entries), len(record.CompactionHistory.Segments))
}
