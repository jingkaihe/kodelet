package panels

import (
	"strings"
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

func TestTemplateSidebar(t *testing.T) {
	template := Template{Name: "board", Title: "Board", HTML: "<p>Board</p>"}
	valid := Sidebar{
		Title: strings.Repeat("日", 60), Collection: "work-1", Label: strings.Repeat("名", 80),
		Where: map[string]any{"done": false, "owner": nil},
	}
	template.Sidebar = &valid
	assert.NoError(t, template.Validate(), "the collection can already exist in the project")
	for _, test := range []struct {
		want   string
		change func(*Sidebar)
	}{
		{"title", func(s *Sidebar) { s.Title = " " }},
		{"title", func(s *Sidebar) { s.Title += "x" }},
		{"collection", func(s *Sidebar) { s.Collection = "" }},
		{"collection", func(s *Sidebar) { s.Collection = "Other/tasks" }},
		{"label", func(s *Sidebar) { s.Label = " " }},
		{"label", func(s *Sidebar) { s.Label += "x" }},
	} {
		sidebar := valid
		test.change(&sidebar)
		template.Sidebar = &sidebar
		assert.ErrorContains(t, template.Validate(), test.want)
	}
}
