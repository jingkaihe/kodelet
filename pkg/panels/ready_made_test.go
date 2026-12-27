package panels

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestReadyMadeValidate(t *testing.T) {
	valid := func() ReadyMade {
		return ReadyMade{
			Name: "board", Title: "Task board", Icon: "board", Sites: []string{"unpkg.com"}, HTML: "<p>Board</p>",
			Collections: []Collection{{Name: "tasks", Description: "Work to do.", Schema: map[string]any{"type": "object"}}},
		}
	}
	assert.NoError(t, valid().Validate())
	for want, change := range map[string]func(*ReadyMade){
		"lowercase letters":        func(p *ReadyMade) { p.Name = "Board" },
		"needs a title":            func(p *ReadyMade) { p.Title = " " },
		"is not a panel icon":      func(p *ReadyMade) { p.Icon = "skull" },
		"is not a site":            func(p *ReadyMade) { p.Sites = []string{"localhost"} },
		"is empty":                 func(p *ReadyMade) { p.HTML = "\n" },
		"collection \"My tasks\"":  func(p *ReadyMade) { p.Collections[0].Name = "My tasks" },
		"a description and a sche": func(p *ReadyMade) { p.Collections[0].Description = "" },
		"\"tasks\" needs a valid":  func(p *ReadyMade) { p.Collections[0].Schema = nil },
	} {
		panel := valid()
		change(&panel)
		assert.ErrorContains(t, panel.Validate(), want)
	}
}
