package anthropic

import (
	"os"
	"testing"

	"github.com/jingkaihe/kodelet/pkg/llm/internal/llmtest"
)

func TestMain(m *testing.M) {
	os.Exit(llmtest.Run(m))
}
