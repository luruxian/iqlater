package pgtest

import (
	"context"
	"testing"

	"entgo.io/ent/dialect"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/project"
)

func TestNewClient_IsolatedSchemas(t *testing.T) {
	first := NewClient(t)
	second := NewClient(t)

	if first.Driver().Dialect() != dialect.Postgres {
		t.Fatalf("dialect = %s, want postgres", first.Driver().Dialect())
	}

	ctx1 := authz.WithTestBypass(ent.NewContext(context.Background(), first))
	ctx2 := authz.WithTestBypass(ent.NewContext(context.Background(), second))
	first.Project.Create().SetName("isolated").SetStatus(project.StatusActive).SaveX(ctx1)

	if n := first.Project.Query().CountX(ctx1); n != 1 {
		t.Fatalf("first schema has %d projects, want 1", n)
	}
	if n := second.Project.Query().CountX(ctx2); n != 0 {
		t.Fatalf("second schema has %d projects, want 0", n)
	}
}

func BenchmarkNewClient(b *testing.B) {
	for b.Loop() {
		NewClient(b)
	}
}
