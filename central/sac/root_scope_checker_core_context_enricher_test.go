//go:build sql_integration

package sac

import (
	"context"
	"math/big"
	"testing"
	"time"

	clusterPgStore "github.com/stackrox/rox/central/cluster/store/cluster/postgres"
	namespaceDataStore "github.com/stackrox/rox/central/namespace/datastore"
	rolePkg "github.com/stackrox/rox/central/role"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/auth/authproviders"
	"github.com/stackrox/rox/pkg/auth/permissions"
	"github.com/stackrox/rox/pkg/features"
	"github.com/stackrox/rox/pkg/fixtures/fixtureconsts"
	"github.com/stackrox/rox/pkg/grpc/authn"
	"github.com/stackrox/rox/pkg/grpc/authn/basic"
	authnService "github.com/stackrox/rox/pkg/grpc/authn/service"
	"github.com/stackrox/rox/pkg/mtls"
	"github.com/stackrox/rox/pkg/postgres"
	"github.com/stackrox/rox/pkg/postgres/pgtest"
	"github.com/stackrox/rox/pkg/sac"
	"github.com/stackrox/rox/pkg/sac/observe"
	"github.com/stackrox/rox/pkg/sac/resources"
	"github.com/stackrox/rox/pkg/testutils/roletest"
	"github.com/stackrox/rox/pkg/uuid"
	"github.com/stretchr/testify/suite"
)

const (
	firstClusterID    = fixtureconsts.Cluster1
	firstClusterName  = "SmokeClusterOne"
	secondClusterID   = fixtureconsts.Cluster2
	secondClusterName = "SmokeClusterTwo"

	firstNamespaceName  = "SmokeNamespaceOne"
	secondNamespaceName = "SmokeNamespaceTwo"
)

var (
	cluster1 = &storage.Cluster{
		Id:   firstClusterID,
		Name: firstClusterName,
	}
	cluster2 = &storage.Cluster{
		Id:   secondClusterID,
		Name: secondClusterName,
	}

	namespace1 = &storage.NamespaceMetadata{
		Id:          fixtureconsts.Namespace1,
		Name:        firstNamespaceName,
		ClusterId:   firstClusterID,
		ClusterName: firstClusterName,
	}
	namespace2 = &storage.NamespaceMetadata{
		Id:          fixtureconsts.Namespace2,
		Name:        secondNamespaceName,
		ClusterId:   firstClusterID,
		ClusterName: firstClusterName,
	}

	acmAccessControlDelegationEnabledCases = map[string]bool{
		"ACM Access control delegation enabled":  true,
		"ACM Access control delegation disabled": false,
	}
)

func TestRootScopeCheckerCoreContextEnricher(t *testing.T) {
	suite.Run(t, new(rootScopeCheckerCoreContextEnricherTestSuite))
}

type rootScopeCheckerCoreContextEnricherTestSuite struct {
	suite.Suite

	authProvider authproviders.Provider

	db postgres.DB
}

func (s *rootScopeCheckerCoreContextEnricherTestSuite) SetupSuite() {
	var err error
	s.authProvider, err = authproviders.NewProvider(
		authproviders.WithEnabled(true),
		authproviders.WithID(uuid.NewDummy().String()),
		authproviders.WithName("Smoke Test Auth Provider"),
	)
	s.Require().NoError(err)

	s.db = pgtest.ForT(s.T())

	ctx := sac.WithAllAccess(s.T().Context())
	clusterStore := clusterPgStore.New(s.db)
	s.Require().NoError(clusterStore.Upsert(ctx, cluster1))
	s.Require().NoError(clusterStore.Upsert(ctx, cluster2))
	namespaceDS, err := namespaceDataStore.GetTestPostgresDataStore(s.T(), s.db)
	s.Require().NoError(err)
	s.Require().NoError(namespaceDS.AddNamespace(ctx, namespace1))
	s.Require().NoError(namespaceDS.AddNamespace(ctx, namespace2))
}

var _ authn.Identity = (*smokeUserIdentity)(nil)

// smokeUserIdentity is a plain user identity: neither a service nor a local
// admin, with the given resolved roles as its only variable part.
type smokeUserIdentity struct {
	roles []permissions.ResolvedRole
}

func (id *smokeUserIdentity) UID() string          { return "smoke-user" }
func (id *smokeUserIdentity) FriendlyName() string { return "Smoke User" }
func (id *smokeUserIdentity) FullName() string     { return "Smoke User" }
func (id *smokeUserIdentity) User() *storage.UserInfo {
	return &storage.UserInfo{Username: "smoke-user"}
}
func (id *smokeUserIdentity) UserDescriptor() *permissions.UserDescriptor {
	return nil
}
func (id *smokeUserIdentity) Permissions() map[string]storage.Access { return nil }
func (id *smokeUserIdentity) Roles() []permissions.ResolvedRole      { return id.roles }
func (id *smokeUserIdentity) Service() *storage.ServiceIdentity      { return nil }
func (id *smokeUserIdentity) Attributes() map[string][]string        { return nil }
func (id *smokeUserIdentity) ValidityPeriod() (time.Time, time.Time) {
	return time.Now(), time.Now().Add(time.Hour)
}
func (id *smokeUserIdentity) ExternalAuthProvider() authproviders.Provider { return nil }

func newServiceIdentity() authn.Identity {
	return authnService.WrapMTLSIdentity(mtls.Identity{
		Subject: mtls.NewSubject("smoke-sensor", storage.ServiceType_SENSOR_SERVICE),
		Serial:  big.NewInt(42),
	})
}

func deploymentReadPermissions() map[string]storage.Access {
	return map[string]storage.Access{
		string(resources.Deployment.Resource): storage.Access_READ_ACCESS,
	}
}

func firstNamespaceAccessScope() *storage.SimpleAccessScope {
	return &storage.SimpleAccessScope{
		Id: "smoke-first-namespace-scope",
		Rules: &storage.SimpleAccessScope_Rules{
			IncludedNamespaces: []*storage.SimpleAccessScope_Rules_Namespace{{
				ClusterName:   firstClusterName,
				NamespaceName: firstNamespaceName,
			}},
		},
	}
}

// scopeCheck is a single scope checker core probe: whether `access` on
// `resource` is allowed in the scope given by `keys` (no keys means checking
// on the global level).
type scopeCheck struct {
	name     string
	resource permissions.ResourceMetadata
	access   storage.Access
	keys     []sac.ScopeKey
	allowed  bool
}

func newScopeCheck(name string, resource permissions.ResourceMetadata, access storage.Access, allowed bool, keys ...sac.ScopeKey) scopeCheck {
	return scopeCheck{
		name:     name,
		resource: resource,
		access:   access,
		keys:     keys,
		allowed:  allowed,
	}
}

func inNamespace(clusterID, namespaceName string) []sac.ScopeKey {
	return []sac.ScopeKey{sac.ClusterScopeKey(clusterID), sac.NamespaceScopeKey(namespaceName)}
}

func (s *rootScopeCheckerCoreContextEnricherTestSuite) TestGetScopedAccessControlContextEnricher() {
	deploymentViewer := roletest.NewResolvedRole("SmokeDeploymentViewer", deploymentReadPermissions(), firstNamespaceAccessScope())
	unrestrictedViewer := roletest.NewResolvedRole("SmokeUnrestrictedViewer", deploymentReadPermissions(), rolePkg.AccessScopeIncludeAll)

	const (
		allowed     = true
		denied      = false
		readAccess  = storage.Access_READ_ACCESS
		writeAccess = storage.Access_READ_WRITE_ACCESS
	)
	denyAllScopeChecks := []scopeCheck{
		newScopeCheck("deny deployment read in namespace", resources.Deployment, readAccess, denied,
			inNamespace(firstClusterID, firstNamespaceName)...),
		newScopeCheck("deny deployment write in namespace", resources.Deployment, writeAccess, denied,
			inNamespace(firstClusterID, firstNamespaceName)...),
		newScopeCheck("deny administration read globally", resources.Administration, readAccess, denied),
	}
	allowAllScopeChecks := []scopeCheck{
		newScopeCheck("allow deployment read in namespace", resources.Deployment, readAccess, allowed,
			inNamespace(firstClusterID, firstNamespaceName)...),
		newScopeCheck("allow deployment write in namespace", resources.Deployment, writeAccess, allowed,
			inNamespace(firstClusterID, firstNamespaceName)...),
		newScopeCheck("allow deployment read in unknown cluster", resources.Deployment, readAccess, allowed,
			inNamespace("unknown-cluster-id", "UnknownNamespace")...),
		newScopeCheck("allow administration write globally", resources.Administration, writeAccess, allowed),
	}
	namespaceScopedChecks := []scopeCheck{
		newScopeCheck("allow deployment read in included namespace", resources.Deployment, readAccess, allowed,
			inNamespace(firstClusterID, firstNamespaceName)...),
		newScopeCheck("deny deployment read in other namespace of same cluster", resources.Deployment, readAccess, denied,
			inNamespace(firstClusterID, secondNamespaceName)...),
		newScopeCheck("deny deployment read in other cluster", resources.Deployment, readAccess, denied,
			inNamespace(secondClusterID, firstNamespaceName)...),
		newScopeCheck("deny deployment write in included namespace", resources.Deployment, writeAccess, denied,
			inNamespace(firstClusterID, firstNamespaceName)...),
		newScopeCheck("deny cluster read without permission", resources.Cluster, readAccess, denied,
			sac.ClusterScopeKey(firstClusterID)),
		newScopeCheck("deny deployment read on global level", resources.Deployment, readAccess, denied),
	}
	readOnlyChecks := []scopeCheck{
		newScopeCheck("allow deployment read in first namespace", resources.Deployment, readAccess, allowed,
			inNamespace(firstClusterID, firstNamespaceName)...),
		newScopeCheck("allow deployment read in other cluster", resources.Deployment, readAccess, allowed,
			inNamespace(secondClusterID, firstNamespaceName)...),
		newScopeCheck("allow deployment read on global level", resources.Deployment, readAccess, allowed),
		newScopeCheck("deny deployment write in first namespace", resources.Deployment, writeAccess, denied,
			inNamespace(firstClusterID, firstNamespaceName)...),
	}

	tests := map[string]struct {
		ctx    context.Context
		checks []scopeCheck
	}{
		"context without identity yields a deny-all scope checker": {
			ctx:    context.Background(),
			checks: denyAllScopeChecks,
		},
		"service identity yields an allow-all scope checker": {
			ctx:    authn.ContextWithIdentity(context.Background(), newServiceIdentity(), s.T()),
			checks: allowAllScopeChecks,
		},
		"basic auth identity (local admin) yields an allow-all scope checker": {
			ctx:    basic.ContextWithAdminIdentity(s.T(), s.authProvider),
			checks: allowAllScopeChecks,
		},
		"user identity without roles yields a deny-all scope checker": {
			ctx:    authn.ContextWithIdentity(context.Background(), &smokeUserIdentity{}, s.T()),
			checks: denyAllScopeChecks,
		},
		"user identity with namespace-scoped role is restricted to the role": {
			ctx: authn.ContextWithIdentity(context.Background(), &smokeUserIdentity{
				roles: []permissions.ResolvedRole{deploymentViewer},
			}, s.T()),
			checks: namespaceScopedChecks,
		},
		"user identity with unrestricted role can read anywhere but not write": {
			ctx: authn.ContextWithIdentity(context.Background(), &smokeUserIdentity{
				roles: []permissions.ResolvedRole{unrestrictedViewer},
			}, s.T()),
			checks: readOnlyChecks,
		},
	}
	for name, tc := range tests {
		s.Run(name, func() {
			for subCaseName, acmAccessControlDelegationEnabled := range acmAccessControlDelegationEnabledCases {
				s.Run(subCaseName, func() {
					ctx := tc.ctx
					if acmAccessControlDelegationEnabled {
						s.T().Setenv(features.ACMAccessControlDelegation.EnvVar(), "true")
						identity := authn.IdentityFromContextOrNil(ctx)
						if identity != nil {
							ctx = permissions.ContextWithResolvedRoles(ctx, identity.Roles())
						}
					}
					baseEnricher := &Enricher{DB: func() postgres.DB { return s.db }}
					contextEnricher := baseEnricher.GetScopedAccessControlContextEnricher(observe.NewAuthzTraceSink())
					enrichedCtx, err := contextEnricher(ctx)
					s.Require().NoError(err)

					for _, check := range tc.checks {
						s.Run(check.name, func() {
							actionAllowed, err := sac.ForResource(check.resource).AccessAllowed(enrichedCtx, check.access, check.keys...)
							s.NoError(err)
							s.Equal(check.allowed, actionAllowed)
						})
					}
				})
			}
		})
	}
}

func (s *rootScopeCheckerCoreContextEnricherTestSuite) TestAuthzTraceAddedOnlyForActiveSink() {
	for name, acmAccessControlDelegationEnabled := range acmAccessControlDelegationEnabledCases {
		s.Run(name, func() {
			if acmAccessControlDelegationEnabled {
				s.T().Setenv(features.ACMAccessControlDelegation.EnvVar(), "true")
			}
			baseEnricher := &Enricher{DB: func() postgres.DB { return s.db }}
			contextEnricher := baseEnricher.GetScopedAccessControlContextEnricher(observe.NewAuthzTraceSink())
			ctx := basic.ContextWithAdminIdentity(s.T(), s.authProvider)
			if acmAccessControlDelegationEnabled {
				identity := authn.IdentityFromContextOrNil(ctx)
				if identity != nil {
					ctx = permissions.ContextWithResolvedRoles(ctx, identity.Roles())
				}
			}

			enrichedCtx, err := contextEnricher(ctx)
			s.Require().NoError(err)
			s.Nil(observe.AuthzTraceFromContext(enrichedCtx), "expected no authz trace while the sink has no subscribers")

			sink := observe.NewAuthzTraceSink()
			_ = sink.Subscribe(context.Background())
			contextEnricher = baseEnricher.GetScopedAccessControlContextEnricher(sink)
			enrichedCtx, err = contextEnricher(ctx)
			s.Require().NoError(err)
			s.NotNil(observe.AuthzTraceFromContext(enrichedCtx), "expected an authz trace while the sink is active")
		})
	}
}

func (s *rootScopeCheckerCoreContextEnricherTestSuite) TestGetEnricherReturnsSingleton() {
	s.Same(GetEnricher(), GetEnricher())
}
