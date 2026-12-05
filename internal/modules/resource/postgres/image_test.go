package postgres_test

import (
	"encoding/json"
	"testing"

	"github.com/sanlilab/localspace/internal/contract"
	"github.com/sanlilab/localspace/internal/modules/resource/postgres"
)

func TestInstanceImagePreservesDataMount(t *testing.T) {
	for _, image := range []string{"", "pgvector/pgvector:pg16"} {
		t.Run(image, func(t *testing.T) {
			var spec contract.ResourceSpec
			data, err := json.Marshal(map[string]any{"owner": "test", "name": "db", "kind": "postgres", "version": 16, "image": image})
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(data, &spec); err != nil {
				t.Fatal(err)
			}
			unit, err := (postgres.Resource{}).Instance(spec, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			want := image
			if want == "" {
				want = "postgres:16"
			}
			if unit.Image != want {
				t.Fatalf("image = %q, want %q", unit.Image, want)
			}
			mount := unit.Mounts[0]
			if mount.Source != contract.DataVolume(spec.Owner, spec.Name) || mount.Target != "/var/lib/postgresql/data" {
				t.Fatalf("data mount changed: %+v", mount)
			}
		})
	}
}
