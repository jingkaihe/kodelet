package panels

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestTemplateValidate(t *testing.T) {
	valid := func() Template {
		return Template{
			Name: "board", Title: "Task board", Icon: "board", Sites: []string{"unpkg.com"}, HTML: "<p>Board</p>",
			Collections: []Collection{{Name: "tasks", Description: "Work to do.", Schema: map[string]any{"type": "object"}}},
		}
	}
	assert.NoError(t, valid().Validate())
	for want, change := range map[string]func(*Template){
		"lowercase letters":        func(p *Template) { p.Name = "Board" },
		"needs a title":            func(p *Template) { p.Title = " " },
		"is not a panel icon":      func(p *Template) { p.Icon = "skull" },
		"is not a site":            func(p *Template) { p.Sites = []string{"localhost"} },
		"is empty":                 func(p *Template) { p.HTML = "\n" },
		"collection \"My tasks\"":  func(p *Template) { p.Collections[0].Name = "My tasks" },
		"a description and a sche": func(p *Template) { p.Collections[0].Description = "" },
		"\"tasks\" needs a valid":  func(p *Template) { p.Collections[0].Schema = nil },
	} {
		panel := valid()
		change(&panel)
		assert.ErrorContains(t, panel.Validate(), want)
	}
}
