package core

import (
	"testing"

	"github.com/sanlilab/localspace/internal/core/state/db"
	"github.com/sanlilab/localspace/internal/core/template"
)

func TestResourceSpecIncludesTemplateImage(t *testing.T) {
	l := &loaded{t: template.Template{Resources: map[string]template.Resource{
		"db": {Kind: "postgres", Version: 16, Image: "pgvector/pgvector:pg16"},
	}}}
	spec := l.specOf("owner", "db", db.Resource{Isolation: "instance"})
	if spec.Image != "pgvector/pgvector:pg16" {
		t.Fatalf("resource image was lost: %+v", spec)
	}
}
