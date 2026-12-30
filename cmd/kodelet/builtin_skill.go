package main

import (
	"context"
	"io/fs"

	"github.com/jingkaihe/kodelet"
	"github.com/jingkaihe/kodelet/pkg/logger"
	"github.com/jingkaihe/kodelet/pkg/skills"
)

// installKodeletSkill gives this machine's agents the guide to the version of
// Kodelet that runs them. A runner works without it, for example in a container
// with a read-only home.
func installKodeletSkill(ctx context.Context) {
	skill, err := fs.Sub(kodelet.Skill, "skills/kodelet")
	if err == nil {
		err = skills.InstallBuiltin(skill, "kodelet")
	}
	if err != nil {
		logger.G(ctx).WithError(err).Warn("could not install the Kodelet skill; agents may not know how to use this version")
	}
}
