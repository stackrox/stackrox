package client

import (
	"context"
	"embed"
	"testing"
	"time"

	"github.com/pkg/errors"
	"github.com/stackrox/rox/config-controller/pkg/client/mocks"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/protoassert"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
)

//go:embed test-policy-1.json test-policy-2.json
var AssetFS embed.FS

func loadPolicies() []*storage.Policy {
	policies := make([]*storage.Policy, 2)
	unmashaller := protojson.UnmarshalOptions{}

	for i, name := range []string{"test-policy-1.json", "test-policy-2.json"} {
		bytes, err := AssetFS.ReadFile(name)
		if err != nil {
			panic(err)
		}

		policyProto := &storage.Policy{}
		if err = unmashaller.Unmarshal(bytes, policyProto); err != nil {
			panic(err)
		}

		policies[i] = policyProto
	}
	return policies
}

type applyMockCentralClient struct {
	mockClient CentralClient
}

func (a *applyMockCentralClient) Apply(c CachedCentralClient) {
	cl := c.(*client)
	cl.centralSvc = a.mockClient
}

func createListPolicies(policies []*storage.Policy) []*storage.ListPolicy {
	ret := make([]*storage.ListPolicy, len(policies))

	for i, policy := range policies {
		lp := storage.ListPolicy{Id: policy.GetId(), Name: policy.GetName()}
		ret[i] = &lp
	}
	return ret
}

func listNotifiers() []*storage.Notifier {
	return []*storage.Notifier{
		{
			Id:   "notifier-1",
			Name: "email-notifier",
		},
		{
			Id:   "notifier-2",
			Name: "jira-notifier",
		},
	}
}

func listClusters() []*storage.Cluster {
	return []*storage.Cluster{
		{
			Id:   "cluster-1",
			Name: "Cluster1",
		},
	}
}

type clientTest struct {
	ctx        context.Context
	policies   []*storage.Policy
	client     CachedCentralClient
	controller *gomock.Controller
	mockClient *mocks.MockCentralClient
}

// setUp loads the policies from embed.FS, creates the mock and cached client
// Every test in this file calls setUp
func setUp(t *testing.T, fn func(*mocks.MockCentralClient, []*storage.Policy)) clientTest {
	policies := loadPolicies()

	controller := gomock.NewController(t)
	mockClient := mocks.NewMockCentralClient(controller)
	o := applyMockCentralClient{
		mockClient: mockClient,
	}

	fn(mockClient, policies)
	ctx := context.Background()
	client, err := New(ctx, &o)
	assert.NoError(t, err, "Unexpected error creating CachedPolicyClient")
	return clientTest{
		ctx:        ctx,
		policies:   policies,
		client:     client,
		controller: controller,
		mockClient: mockClient,
	}
}

// TestCachedClientList validates that the cached client lists policies as expected
func TestCachedClientList(t *testing.T) {

	clientTest := setUp(t, func(mockClient *mocks.MockCentralClient, policies []*storage.Policy) {
		mockClient.EXPECT().ListPolicies(gomock.Any()).Return(createListPolicies(policies), nil).Times(1)
		mockClient.EXPECT().GetPolicy(gomock.Any(), policies[0].GetId()).Return(policies[0], nil).Times(1)
		mockClient.EXPECT().GetPolicy(gomock.Any(), policies[1].GetId()).Return(policies[1], nil).Times(1)
		mockClient.EXPECT().ListNotifiers(gomock.Any()).Return(listNotifiers(), nil).Times(1)
		mockClient.EXPECT().ListClusters(gomock.Any()).Return(listClusters(), nil).Times(1)
		mockClient.EXPECT().TokenExchange(gomock.Any()).Return(nil).Times(1)
	})
	defer clientTest.controller.Finish()

	returnedPolicies, err := clientTest.client.ListPolicies(clientTest.ctx)

	assert.NoError(t, err, "Unexpected error listing policies")
	assert.Equal(t, 2, len(returnedPolicies), "Wrong size of returned policy list")
	protoassert.ElementsMatch(t, clientTest.policies, returnedPolicies)
}

// TestCachedClientGet checks that lookups see edits and deletions even with a warm cache.
func TestCachedClientGet(t *testing.T) {
	clientTest := setUp(t, func(mockClient *mocks.MockCentralClient, policies []*storage.Policy) {
		mockClient.EXPECT().ListPolicies(gomock.Any()).Return(createListPolicies(policies), nil).Times(1)
		mockClient.EXPECT().GetPolicy(gomock.Any(), policies[0].GetId()).Return(policies[0], nil).Times(1)
		mockClient.EXPECT().GetPolicy(gomock.Any(), policies[1].GetId()).Return(policies[1], nil).Times(1)
		mockClient.EXPECT().TokenExchange(gomock.Any()).Return(nil).Times(1)
		mockClient.EXPECT().ListNotifiers(gomock.Any()).Return(listNotifiers(), nil).Times(1)
		mockClient.EXPECT().ListClusters(gomock.Any()).Return(listClusters(), nil).Times(1)
	})
	defer clientTest.controller.Finish()

	ctx, mockClient := clientTest.ctx, clientTest.mockClient
	request := clientTest.policies[0].CloneVT()
	request.Name = "  " + request.GetName() + "  "
	stored := clientTest.policies[0].CloneVT()
	stored.Disabled = !request.GetDisabled()
	gomock.InOrder(
		mockClient.EXPECT().PutPolicy(ctx, request).Return(nil),
		mockClient.EXPECT().TokenExchange(ctx).Return(nil),
		mockClient.EXPECT().GetPolicy(ctx, request.GetId()).Return(stored, nil),
	)
	require.NoError(t, clientTest.client.UpdatePolicy(ctx, request))
	require.NoError(t, clientTest.client.EnsureFresh(ctx))
	returnedPolicy, exists, err := clientTest.client.GetPolicy(ctx, request.GetName())
	require.NoError(t, err)
	require.True(t, exists)
	protoassert.Equal(t, stored, returnedPolicy)

	notFound := status.Error(codes.NotFound, "policy deleted")
	for name, getErr := range map[string]error{
		"NotFound falls back to list lookup":         notFound,
		"wrapped NotFound falls back to list lookup": errors.Wrap(notFound, "GET policy failed"),
	} {
		t.Run(name, func(t *testing.T) {
			gomock.InOrder(
				mockClient.EXPECT().GetPolicy(ctx, request.GetId()).Return(nil, getErr),
				mockClient.EXPECT().ListPolicies(ctx).Return(createListPolicies(clientTest.policies[1:]), nil),
			)
			policy, found, err := clientTest.client.GetPolicy(ctx, request.GetName())
			require.NoError(t, err)
			assert.False(t, found)
			assert.Nil(t, policy)
		})
	}

	replacement := clientTest.policies[0].CloneVT()
	replacement.Id = "replacement-id"
	replacement.IsDefault = true
	gomock.InOrder(
		mockClient.EXPECT().GetPolicy(ctx, request.GetId()).Return(nil, notFound),
		mockClient.EXPECT().ListPolicies(ctx).Return(createListPolicies([]*storage.Policy{replacement}), nil),
		mockClient.EXPECT().GetPolicy(ctx, replacement.GetId()).Return(replacement, nil),
	)
	returnedPolicy, exists, err = clientTest.client.GetPolicy(ctx, request.GetName())
	require.NoError(t, err)
	require.True(t, exists)
	protoassert.Equal(t, replacement, returnedPolicy)
}

// TestCachedClientDelete validates that the cached client deletes policies as expected
func TestCachedClientDelete(t *testing.T) {
	newPolicyDeclarative := storage.Policy{
		Name:            "This is a new declarative policy",
		Description:     "A really good description",
		LifecycleStages: []storage.LifecycleStage{storage.LifecycleStage_BUILD},
		Severity:        storage.Severity_CRITICAL_SEVERITY,
		PolicySections: []*storage.PolicySection{{
			SectionName: "Section A",
			PolicyGroups: []*storage.PolicyGroup{{
				FieldName: "Image",
				Values: []*storage.PolicyValue{{
					Value: "hello",
				}},
			}},
		}},
	}

	mockDecPolicyToReturn := newPolicyDeclarative.CloneVT()
	mockDecPolicyToReturn.Id = "dec123"
	mockDecPolicyToReturn.Source = storage.PolicySource_DECLARATIVE

	newPolicyImperative := storage.Policy{
		Name:            "This is a new imperative policy",
		Description:     "A really good description",
		LifecycleStages: []storage.LifecycleStage{storage.LifecycleStage_BUILD},
		Severity:        storage.Severity_CRITICAL_SEVERITY,
		PolicySections: []*storage.PolicySection{{
			SectionName: "Section A",
			PolicyGroups: []*storage.PolicyGroup{{
				FieldName: "Image",
				Values: []*storage.PolicyValue{{
					Value: "hello",
				}},
			}},
		}},
	}

	mockImpPolicyToReturn := newPolicyImperative.CloneVT()
	mockImpPolicyToReturn.Id = "imp123"

	clientTest := setUp(t, func(mockClient *mocks.MockCentralClient, policies []*storage.Policy) {
		mockClient.EXPECT().ListPolicies(gomock.Any()).Return(createListPolicies(policies), nil).Times(1)
		mockClient.EXPECT().GetPolicy(gomock.Any(), policies[0].GetId()).Return(policies[0], nil).Times(1)
		mockClient.EXPECT().GetPolicy(gomock.Any(), policies[1].GetId()).Return(policies[1], nil).Times(1)
		mockClient.EXPECT().PostPolicy(gomock.Any(), &newPolicyDeclarative).Return(mockDecPolicyToReturn, nil).Times(1)
		mockClient.EXPECT().PostPolicy(gomock.Any(), &newPolicyImperative).Return(mockImpPolicyToReturn, nil).Times(1)
		mockClient.EXPECT().GetPolicy(gomock.Any(), mockDecPolicyToReturn.GetId()).Return(mockDecPolicyToReturn, nil)
		mockClient.EXPECT().GetPolicy(gomock.Any(), mockImpPolicyToReturn.GetId()).Return(mockImpPolicyToReturn, nil)
		mockClient.EXPECT().DeletePolicy(gomock.Any(), mockDecPolicyToReturn.GetId()).Return(nil).Times(1)
		mockClient.EXPECT().ListNotifiers(gomock.Any()).Return(listNotifiers(), nil).Times(1)
		mockClient.EXPECT().ListClusters(gomock.Any()).Return(listClusters(), nil).Times(1)
		mockClient.EXPECT().TokenExchange(gomock.Any()).Return(nil).Times(1)
	})
	defer clientTest.controller.Finish()

	createdDecPolicy, err := clientTest.client.CreatePolicy(clientTest.ctx, &newPolicyDeclarative)

	assert.NoError(t, err, "Unexpected error creating a policy")
	assert.Equal(t, "dec123", createdDecPolicy.GetId())

	err = clientTest.client.DeletePolicy(clientTest.ctx, createdDecPolicy.GetId())
	assert.NoError(t, err, "Unexpected error deleting the policy")

	createdImpPolicy, err := clientTest.client.CreatePolicy(clientTest.ctx, &newPolicyImperative)

	assert.NoError(t, err, "Unexpected error creating a policy")
	assert.Equal(t, "imp123", createdImpPolicy.GetId())

	err = clientTest.client.DeletePolicy(clientTest.ctx, createdImpPolicy.GetId())
	assert.Error(t, err, "Did not receive expected error while deleting non declarative/externally managed policy")

	t.Run("already absent from Central", func(t *testing.T) {
		cached := clientTest.client.(*client)
		policy := clientTest.policies[0]
		ctx := clientTest.ctx
		require.Contains(t, cached.policyObjectCache, policy.GetId())
		require.Contains(t, cached.policyNameToIDCache, policy.GetName())
		clientTest.mockClient.EXPECT().GetPolicy(ctx, policy.GetId()).Return(nil,
			errors.Wrap(status.Error(codes.NotFound, "policy deleted"), "GET policy failed"))
		clientTest.mockClient.EXPECT().DeletePolicy(ctx, policy.GetId()).Times(0)
		require.NoError(t, cached.DeletePolicy(ctx, policy.GetId()))
		assert.NotContains(t, cached.policyObjectCache, policy.GetId())
		assert.NotContains(t, cached.policyNameToIDCache, policy.GetName())
	})
}

// TestCachedClientCreate validates that the cached client creates policies as expected
func TestCachedClientCreate(t *testing.T) {
	newPolicy := storage.Policy{
		Name:            "This is a new policy",
		Description:     "A really good description",
		LifecycleStages: []storage.LifecycleStage{storage.LifecycleStage_BUILD},
		Severity:        storage.Severity_CRITICAL_SEVERITY,
		PolicySections: []*storage.PolicySection{{
			SectionName: "Section A",
			PolicyGroups: []*storage.PolicyGroup{{
				FieldName: "Image",
				Values: []*storage.PolicyValue{{
					Value: "hello",
				}},
			}},
		}},
	}

	mockPolicyToReturn := newPolicy.CloneVT()
	mockPolicyToReturn.Id = "abc123"

	clientTest := setUp(t, func(mockClient *mocks.MockCentralClient, policies []*storage.Policy) {
		mockClient.EXPECT().ListPolicies(gomock.Any()).Return(createListPolicies(policies), nil).Times(1)
		mockClient.EXPECT().GetPolicy(gomock.Any(), policies[0].GetId()).Return(policies[0], nil).Times(1)
		mockClient.EXPECT().GetPolicy(gomock.Any(), policies[1].GetId()).Return(policies[1], nil).Times(1)
		mockClient.EXPECT().PostPolicy(gomock.Any(), &newPolicy).Return(mockPolicyToReturn, nil).Times(1)
		mockClient.EXPECT().ListNotifiers(gomock.Any()).Return(listNotifiers(), nil).Times(1)
		mockClient.EXPECT().ListClusters(gomock.Any()).Return(listClusters(), nil).Times(1)
		mockClient.EXPECT().TokenExchange(gomock.Any()).Return(nil).Times(1)
	})
	defer clientTest.controller.Finish()

	createdPolicy, err := clientTest.client.CreatePolicy(clientTest.ctx, &newPolicy)

	assert.NoError(t, err, "Unexpected error creating a policy")
	assert.Equal(t, "abc123", createdPolicy.GetId())
}

// TestCachedClientUpdate validates that the cached client updates policies as expected
func TestCachedClientUpdate(t *testing.T) {
	clientTest := setUp(t, func(mockClient *mocks.MockCentralClient, policies []*storage.Policy) {
		mockClient.EXPECT().ListPolicies(gomock.Any()).Return(createListPolicies(policies), nil).Times(1)
		mockClient.EXPECT().GetPolicy(gomock.Any(), policies[0].GetId()).Return(policies[0], nil).Times(1)
		mockClient.EXPECT().GetPolicy(gomock.Any(), policies[1].GetId()).Return(policies[1], nil).Times(1)
		mockClient.EXPECT().ListNotifiers(gomock.Any()).Return(listNotifiers(), nil).Times(1)
		mockClient.EXPECT().ListClusters(gomock.Any()).Return(listClusters(), nil).Times(1)
		mockClient.EXPECT().TokenExchange(gomock.Any()).Return(nil).Times(1)
	})
	defer clientTest.controller.Finish()

	policyToUpdate := clientTest.policies[0]
	policyToUpdate.Description = "Update this description"
	policyToUpdate.Source = storage.PolicySource_DECLARATIVE
	clientTest.mockClient.EXPECT().PutPolicy(gomock.Any(), policyToUpdate).Return(nil).Times(1)

	err := clientTest.client.UpdatePolicy(clientTest.ctx, policyToUpdate)

	assert.NoError(t, err, "Unexpected error updating a policy")
}

// TestCachedClientFlushCacheNoUpdate validates that the cached client flushes the cache as expected
// In this test, FlushCache is a no-op since the last updated timestamp is too recent.
func TestCachedClientFlushCacheNoUpdate(t *testing.T) {
	clientTest := setUp(t, func(mockClient *mocks.MockCentralClient, policies []*storage.Policy) {
		mockClient.EXPECT().ListPolicies(gomock.Any()).Return(createListPolicies(policies), nil).Times(1)
		mockClient.EXPECT().GetPolicy(gomock.Any(), policies[0].GetId()).Return(policies[0], nil).Times(1)
		mockClient.EXPECT().GetPolicy(gomock.Any(), policies[1].GetId()).Return(policies[1], nil).Times(1)
		mockClient.EXPECT().ListNotifiers(gomock.Any()).Return(listNotifiers(), nil).Times(1)
		mockClient.EXPECT().ListClusters(gomock.Any()).Return(listClusters(), nil).Times(1)
		mockClient.EXPECT().TokenExchange(gomock.Any()).Return(nil).Times(1)
	})
	defer clientTest.controller.Finish()

	err := clientTest.client.FlushCache(clientTest.ctx)

	assert.NoError(t, err, "Unexpected error flushing cache")
}

// TestCachedClientFlushCacheWithUpdate validates that the cached client flushes the cache as expected
// In this test, the last updated timestamp is "hacked" to make it appear older so as to trigger a real flush.
func TestCachedClientFlushCacheWithUpdate(t *testing.T) {
	clientTest := setUp(t, func(mockClient *mocks.MockCentralClient, policies []*storage.Policy) {
		mockClient.EXPECT().ListPolicies(gomock.Any()).Return(createListPolicies(policies), nil).Times(2)
		mockClient.EXPECT().GetPolicy(gomock.Any(), policies[0].GetId()).Return(policies[0], nil).Times(2)
		mockClient.EXPECT().GetPolicy(gomock.Any(), policies[1].GetId()).Return(policies[1], nil).Times(2)
		mockClient.EXPECT().ListNotifiers(gomock.Any()).Return(listNotifiers(), nil).AnyTimes()
		mockClient.EXPECT().ListClusters(gomock.Any()).Return(listClusters(), nil).AnyTimes()
		mockClient.EXPECT().TokenExchange(gomock.Any()).Return(nil).Times(1)
	})
	defer clientTest.controller.Finish()

	clientImpl := clientTest.client.(*client)
	clientImpl.lastUpdated = time.Now().Add(time.Second * -11)

	err := clientTest.client.FlushCache(clientTest.ctx)

	assert.NoError(t, err, "Unexpected error flushing cache")
}

// TestCachedClientEnsureFreshNoUpdate validates that EnsureFresh works as expected
// In this test, EnsureFresh is a no-op since the last updated timestamp is too recent.
func TestCachedClientEnsureFreshNoUpdate(t *testing.T) {
	clientTest := setUp(t, func(mockClient *mocks.MockCentralClient, policies []*storage.Policy) {
		mockClient.EXPECT().ListPolicies(gomock.Any()).Return(createListPolicies(policies), nil).Times(1)
		mockClient.EXPECT().GetPolicy(gomock.Any(), policies[0].GetId()).Return(policies[0], nil).Times(1)
		mockClient.EXPECT().GetPolicy(gomock.Any(), policies[1].GetId()).Return(policies[1], nil).Times(1)
		mockClient.EXPECT().ListNotifiers(gomock.Any()).Return(listNotifiers(), nil).Times(1)
		mockClient.EXPECT().ListClusters(gomock.Any()).Return(listClusters(), nil).Times(1)
		mockClient.EXPECT().TokenExchange(gomock.Any()).Return(nil).Times(2)
	})
	defer clientTest.controller.Finish()

	err := clientTest.client.EnsureFresh(clientTest.ctx)

	assert.NoError(t, err, "Unexpected error flushing cache")
}

// TestCachedClientEnsureFreshWithUpdate validates that EnsureFresh works as expected
// In this test, the last updated timestamp is "hacked" to make it appear older so as to trigger a real flush.
func TestCachedClientEnsureFreshWithUpdate(t *testing.T) {
	clientTest := setUp(t, func(mockClient *mocks.MockCentralClient, policies []*storage.Policy) {
		mockClient.EXPECT().ListPolicies(gomock.Any()).Return(createListPolicies(policies), nil).Times(2)
		mockClient.EXPECT().GetPolicy(gomock.Any(), policies[0].GetId()).Return(policies[0], nil).Times(2)
		mockClient.EXPECT().GetPolicy(gomock.Any(), policies[1].GetId()).Return(policies[1], nil).Times(2)
		mockClient.EXPECT().ListNotifiers(gomock.Any()).Return(listNotifiers(), nil).AnyTimes()
		mockClient.EXPECT().ListClusters(gomock.Any()).Return(listClusters(), nil).AnyTimes()
		mockClient.EXPECT().TokenExchange(gomock.Any()).Return(nil).Times(2)
	})
	defer clientTest.controller.Finish()

	clientImpl := clientTest.client.(*client)
	clientImpl.lastUpdated = time.Now().Add(time.Minute * -6)

	err := clientTest.client.EnsureFresh(clientTest.ctx)

	assert.NoError(t, err, "Unexpected error flushing cache")
}
