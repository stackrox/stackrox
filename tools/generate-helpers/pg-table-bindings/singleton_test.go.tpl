{{- $ := . }}
{{- $name := .TrimmedType|lowerCamelCase }}

{{- $namePrefix := .Table|upperCamelCase}}

//go:build sql_integration

package postgres

import (
	"context"
	"fmt"
	"testing"

	"github.com/stackrox/rox/pkg/postgres"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/env"
	"github.com/stackrox/rox/pkg/postgres/pgtest"
	"github.com/stackrox/rox/pkg/protoassert"
	"github.com/stackrox/rox/pkg/sac"
	"github.com/stackrox/rox/pkg/testutils"
	"github.com/stackrox/rox/pkg/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/suite"
)

type {{$namePrefix}}StoreSuite struct {
	suite.Suite
	store Store
	testDB *pgtest.TestPostgres
}

func Test{{$namePrefix}}Store(t *testing.T) {
	suite.Run(t, new({{$namePrefix}}StoreSuite))
}

func (s *{{$namePrefix}}StoreSuite) SetupTest() {
	s.testDB = pgtest.ForT(s.T())
	s.store = New(s.testDB.DB)
}


func (s *{{$namePrefix}}StoreSuite) TestStore() {
    ctx := sac.WithAllAccess(context.Background())

	store := s.store

	{{$name}} := &{{.Type}}{}
	s.NoError(testutils.FullInit({{$name}}, testutils.SimpleInitializer(), testutils.JSONFieldsFilter))

	found{{.TrimmedType|upperCamelCase}}, exists, err := store.Get(ctx)
	s.NoError(err)
	s.False(exists)
	s.Nil(found{{.TrimmedType|upperCamelCase}})

	exists, err = store.Exists(ctx)
	s.NoError(err)
	s.False(exists)

    withNoAccessCtx := sac.WithNoAccess(ctx)

	s.NoError(store.Upsert(ctx, {{$name}}))
	found{{.TrimmedType|upperCamelCase}}, exists, err = store.Get(ctx)
	s.NoError(err)
	s.True(exists)
	protoassert.Equal(s.T(), {{$name}}, found{{.TrimmedType|upperCamelCase}})

	exists, err = store.Exists(ctx)
	s.NoError(err)
	s.True(exists)

	s.NoError(store.Delete(ctx))
	found{{.TrimmedType|upperCamelCase}}, exists, err = store.Get(ctx)
	s.NoError(err)
	s.False(exists)
	s.Nil(found{{.TrimmedType|upperCamelCase}})

	exists, err = store.Exists(ctx)
	s.NoError(err)
	s.False(exists)

	exists, err = store.Exists(withNoAccessCtx)
	s.NoError(err)
	s.False(exists)

    s.ErrorIs(store.Delete(withNoAccessCtx), sac.ErrResourceAccessDenied)

	{{$name}} = &{{.Type}}{}
	s.NoError(testutils.FullInit({{$name}}, testutils.SimpleInitializer(), testutils.JSONFieldsFilter))
	s.NoError(store.Upsert(ctx, {{$name}}))

	found{{.TrimmedType|upperCamelCase}}, exists, err = store.Get(ctx)
	s.NoError(err)
	s.True(exists)
	protoassert.Equal(s.T(), {{$name}}, found{{.TrimmedType|upperCamelCase}})

	{{$name}} = &{{.Type}}{}
	s.NoError(testutils.FullInit({{$name}}, testutils.SimpleInitializer(), testutils.JSONFieldsFilter))
	s.NoError(store.Upsert(ctx, {{$name}}))

	found{{.TrimmedType|upperCamelCase}}, exists, err = store.Get(ctx)
	s.NoError(err)
	s.True(exists)
	protoassert.Equal(s.T(), {{$name}}, found{{.TrimmedType|upperCamelCase}})
}

func (s *{{$namePrefix}}StoreSuite) TestGetWithTransactionContext() {
	ctx := sac.WithAllAccess(context.Background())
	store := s.store

	{{$name}} := &{{.Type}}{}
	s.NoError(testutils.FullInit({{$name}}, testutils.SimpleInitializer(), testutils.JSONFieldsFilter))
	s.NoError(store.Upsert(ctx, {{$name}}))

	// Create explicit transaction
	tx, err := s.testDB.DB.Begin(ctx)
	s.NoError(err)
	defer tx.Rollback(ctx)

	// Pass transaction context to Get
	txCtx := postgres.ContextWithTx(ctx, tx)
	retrieved, exists, err := store.Get(txCtx)

	s.NoError(err)
	s.True(exists)
	protoassert.Equal(s.T(), {{$name}}, retrieved)

	exists, err = store.Exists(txCtx)
	s.NoError(err)
	s.True(exists)
}
