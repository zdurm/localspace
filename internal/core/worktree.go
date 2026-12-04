package core

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/sanlilab/localspace/internal/contract"
	"github.com/sanlilab/localspace/internal/core/source"
	"github.com/sanlilab/localspace/internal/core/template"
)

// WorkspaceAt implements [contract.Core]: the worktree-mode workspace of the git worktree dir is in, named after
// its branch. With create, a missing workspace is recorded from the worktree's .localspace.yaml.
func (c *Core) WorkspaceAt(ctx context.Context, dir string, create bool) (string, error) {
	notHere := contract.Errorf(contract.Invalid,
		"name a workspace, or run lo up inside a worktree of a repository with %s", template.RepoFileName)

	co, err := source.CheckoutOf(ctx, dir)
	if err != nil {
		return "", notHere
	}

	file := filepath.Join(co.Top, template.RepoFileName)
	if !exists(file) {
		return "", notHere
	}

	if co.Branch == "HEAD" {
		return "", contract.Errorf(contract.Invalid,
			"%s is on a detached HEAD; check out a branch, whose name becomes the workspace's", co.Top)
	}

	name := strings.ReplaceAll(co.Branch, "/", "-")

	t, err := c.loadTemplate(co.Top, file, template.WorktreeMode)
	if err != nil {
		return "", err
	}
	if t.Group != "" {
		name = t.Group + "--" + name
	}

	row, err := c.store.Q().GetWorkspaceByName(ctx, name)

	switch {
	case err == nil:
		if row.Mode != contract.ModeWorktree || row.TemplateDir != co.Top {
			return "", contract.Errorf(contract.Conflict,
				"workspace %s already exists for %s; rename the branch or remove that workspace", name,
				row.TemplateDir)
		}

		return name, nil
	case !errors.Is(err, sql.ErrNoRows):
		return "", fmt.Errorf("read workspace %s: %w", name, err)
	case !create:
		return "", contract.Errorf(contract.NotFound, "no workspace for %s; run lo up here first", co.Top)
	}

	slug, err := checkName(name)
	if err != nil {
		return "", err
	}

	s := contract.Source{
		Repo: co.Repo, Services: t.SourceServices(), Ref: co.Branch,
		ChosenBy: contract.ChosenExplicitly, Location: contract.InWorktree, Worktree: co.Top, Commit: co.Commit,
	}

	_, err = c.create(ctx, creation{
		name: name, slug: slug, template: co.Repo, dir: co.Top, file: file, mode: contract.ModeWorktree,
		t: t, sources: []contract.Source{s},
	})

	return name, err
}
