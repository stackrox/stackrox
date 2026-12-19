package service

import (
	"context"
	"errors"
	"regexp"
	"testing"

	"github.com/stackrox/rox/central/config/datastore"
	storeMocks "github.com/stackrox/rox/central/config/store/mocks"
	customMetrics "github.com/stackrox/rox/central/metrics/custom"
	"github.com/stackrox/rox/central/platform/matcher"
	v1 "github.com/stackrox/rox/generated/api/v1"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/env"
	"github.com/stackrox/rox/pkg/sac"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestPlatformComponentUpdatesApplyStoredRules(t *testing.T) {
	t.Setenv(env.OfflineModeEnv.EnvVar(), "true")
	customRule := &storage.PlatformComponentConfig_Rule{
		Name: "custom rule",
		NamespaceRule: &storage.PlatformComponentConfig_Rule_NamespaceRule{
			Regex: "^my-platform$",
		},
	}
	for endpoint, update := range map[string]func(*serviceImpl, context.Context, []*storage.PlatformComponentConfig_Rule) error{
		"UpdatePlatformComponentConfig": func(s *serviceImpl, ctx context.Context, rules []*storage.PlatformComponentConfig_Rule) error {
			_, err := s.UpdatePlatformComponentConfig(ctx, &v1.PutPlatformComponentConfigRequest{Rules: rules})
			return err
		},
		"PutConfig": func(s *serviceImpl, ctx context.Context, rules []*storage.PlatformComponentConfig_Rule) error {
			_, err := s.PutConfig(ctx, &v1.PutConfigRequest{Config: &storage.Config{
				PublicConfig: &storage.PublicConfig{},
				PrivateConfig: &storage.PrivateConfig{
					VulnerabilityExceptionConfig: &storage.VulnerabilityExceptionConfig{
						ExpiryOptions: &storage.VulnerabilityExceptionConfig_ExpiryOptions{
							DayOptions:        []*storage.DayOption{{NumDays: 14, Enabled: true}},
							FixableCveOptions: &storage.VulnerabilityExceptionConfig_FixableCVEOptions{},
						},
					},
				},
				PlatformComponentConfig: &storage.PlatformComponentConfig{Rules: rules},
			}})
			return err
		},
	} {
		t.Run(endpoint, func(t *testing.T) {
			for name, rules := range map[string][]*storage.PlatformComponentConfig_Rule{
				"empty rules":  nil,
				"custom rules": {customRule},
			} {
				t.Run(name, func(t *testing.T) {
					ctx := sac.WithAllAccess(context.Background())
					store := storeMocks.NewMockStore(gomock.NewController(t))
					store.EXPECT().Get(gomock.Any()).Return(&storage.Config{}, true, nil).Times(2)
					store.EXPECT().Upsert(ctx, gomock.Any()).Return(nil)
					ds := datastore.New(store)
					platformMatcher := matcher.New(ds)
					s := New(ds, platformConfigTestMetricsRunner{}).(*serviceImpl)
					s.applyPlatformComponentRegexes = platformMatcher.SetRegexes

					require.NoError(t, update(s, ctx, rules))
					for namespace, want := range map[string]bool{
						"kube-system":    true,
						"cert-manager":   true,
						"my-platform":    len(rules) > 0,
						"my-application": false,
					} {
						got, err := platformMatcher.MatchDeployment(&storage.Deployment{Namespace: namespace})
						require.NoError(t, err)
						assert.Equal(t, want, got, namespace)
					}
				})
			}

			t.Run("invalid regex", func(t *testing.T) {
				store := storeMocks.NewMockStore(gomock.NewController(t))
				s := New(datastore.New(store), platformConfigTestMetricsRunner{}).(*serviceImpl)
				s.applyPlatformComponentRegexes = func([]*regexp.Regexp) {
					t.Error("invalid rules reached the matcher")
				}
				invalidRule := customRule.CloneVT()
				invalidRule.NamespaceRule.Regex = "["

				err := update(s, sac.WithAllAccess(context.Background()), []*storage.PlatformComponentConfig_Rule{invalidRule})
				require.ErrorContains(t, err, "error parsing regexp")
			})

			t.Run("storage error", func(t *testing.T) {
				ctx := sac.WithAllAccess(context.Background())
				writeErr := errors.New("storage write failed")
				store := storeMocks.NewMockStore(gomock.NewController(t))
				store.EXPECT().Get(ctx).Return(&storage.Config{}, true, nil)
				store.EXPECT().Upsert(ctx, gomock.Any()).Return(writeErr)
				s := New(datastore.New(store), platformConfigTestMetricsRunner{}).(*serviceImpl)
				s.applyPlatformComponentRegexes = func([]*regexp.Regexp) {
					t.Error("unsaved rules reached the matcher")
				}

				require.ErrorIs(t, update(s, ctx, nil), writeErr)
			})
		})
	}
}

type platformConfigTestMetricsRunner struct {
	customMetrics.Runner
}

func (platformConfigTestMetricsRunner) ValidateConfiguration(*storage.PrometheusMetrics) (customMetrics.RunnerConfiguration, error) {
	return nil, nil
}

func (platformConfigTestMetricsRunner) Reconfigure(customMetrics.RunnerConfiguration) {}
