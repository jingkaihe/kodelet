package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/jingkaihe/kodelet/pkg/extensions"
	"github.com/jingkaihe/kodelet/pkg/panels"
	"github.com/pkg/errors"
)

// The runtime normally ignores invalid or duplicate registrations. Include the
// reason in an authoring failure rather than silently trying another template.
type templateDiagnostics struct {
	mu       sync.Mutex
	problems []string
}

func (d *templateDiagnostics) ReportDiagnostic(_ context.Context, diagnostic extensions.Diagnostic) {
	if strings.HasPrefix(diagnostic.Message, "skipped panel template ") {
		d.mu.Lock()
		d.problems = append(d.problems, diagnostic.Message)
		d.mu.Unlock()
	}
}

func trialTemplate(ctx context.Context, workspace, path, name string) (*panels.Template, error) {
	root := filepath.Join(workspace, "extensions")
	if err := stagePanelExtension(root, path); err != nil {
		return nil, errors.Wrap(err, "could not prepare --extension")
	}
	// This companion runs one command per process. Both the host's
	// extension.initialize dataDir and the child read this setting.
	const key = "KODELET_BASE_PATH"
	previous, set := os.LookupEnv(key)
	if err := os.Setenv(key, filepath.Join(workspace, "state")); err != nil {
		return nil, err
	}
	defer func() {
		if set {
			_ = os.Setenv(key, previous)
		} else {
			_ = os.Unsetenv(key)
		}
	}()
	var diagnostics templateDiagnostics
	runtime, err := extensions.NewRuntime(extensions.ContextWithDiagnosticSink(ctx, &diagnostics),
		extensions.WithWorkingDir(workspace),
		extensions.WithRoots(extensions.Root{Dir: root, Kind: extensions.SourceKindLocalStandalone}),
	)
	if err != nil {
		return nil, err
	}
	defer runtime.Close()
	if err := runtime.InitializationError(); err != nil {
		return nil, errors.Wrap(err, "could not initialize the extension")
	}
	diagnostics.mu.Lock()
	defer diagnostics.mu.Unlock()
	if len(diagnostics.problems) > 0 {
		return nil, errors.New(strings.Join(diagnostics.problems, "; "))
	}
	templates := runtime.PanelTemplates()
	if len(templates) == 0 {
		return nil, errors.New("the extension offered no project panel templates on the runner")
	}
	var ids []string
	for _, template := range templates {
		if name == template.ID || name == template.Name || (name == "" && len(templates) == 1) {
			return &template, nil
		}
		ids = append(ids, template.ID)
	}
	return nil, errors.Errorf("select --template from: %s", strings.Join(ids, ", "))
}

// Never point discovery at the caller's directory, PATH or installed extensions.
// An executable on its own must be self-contained; a bundle may use siblings.
func stagePanelExtension(root, path string) error {
	path, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.IsDir() {
		if err := validateTrialExtension(path); err != nil {
			return err
		}
		return os.CopyFS(filepath.Join(root, info.Name()), os.DirFS(path))
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 ||
		!strings.HasPrefix(info.Name(), "kodelet-extension-") || info.Name() == "kodelet-extension-" {
		return errors.New("expected a regular executable named kodelet-extension-<name>")
	}
	if err := os.Mkdir(root, 0o700); err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(root, info.Name()), data, 0o700)
}
