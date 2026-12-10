package oidc

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/hashicorp/go-retryablehttp"
	"github.com/pkg/errors"
	"github.com/stackrox/rox/pkg/auth/authproviders"
	"github.com/stackrox/rox/pkg/auth/authproviders/oidc/internal/endpoint"
	"github.com/stackrox/rox/pkg/auth/tokens"
	"github.com/stackrox/rox/pkg/errox"
	"github.com/stackrox/rox/pkg/set"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
)

var (
	_ authproviders.RefreshTokenEnabledBackend = (*backendImpl)(nil)
)

func TestMerge(t *testing.T) {
	for _, testCase := range []struct {
		desc           string
		oldConfig      map[string]string
		newConfig      map[string]string
		expectedConfig map[string]string
	}{
		{
			"old config with client secret, new config wants to use client secret but is empty",
			map[string]string{
				DontUseClientSecretConfigKey: "false",
				ClientSecretConfigKey:        "SECRET",
			},
			map[string]string{
				DontUseClientSecretConfigKey: "false",
			},
			map[string]string{
				DontUseClientSecretConfigKey: "false",
				ClientSecretConfigKey:        "SECRET",
			},
		},
		{
			"old config with client secret, new config wants to use client secret and specifies a new one",
			map[string]string{
				DontUseClientSecretConfigKey: "false",
				ClientSecretConfigKey:        "SECRET",
			},
			map[string]string{
				DontUseClientSecretConfigKey: "false",
				ClientSecretConfigKey:        "NEWSECRET",
			},
			map[string]string{
				DontUseClientSecretConfigKey: "false",
				ClientSecretConfigKey:        "NEWSECRET",
			},
		},
		{
			"old config with no client secret, new config wants to use client secret",
			map[string]string{
				DontUseClientSecretConfigKey: "true",
			},
			map[string]string{
				DontUseClientSecretConfigKey: "false",
				ClientSecretConfigKey:        "NEWSECRET",
			},
			map[string]string{
				DontUseClientSecretConfigKey: "false",
				ClientSecretConfigKey:        "NEWSECRET",
			},
		},
	} {
		c := testCase
		t.Run(c.desc, func(t *testing.T) {
			f := &factory{}
			merged := f.MergeConfig(c.newConfig, c.oldConfig)
			assert.Equal(t, c.expectedConfig, merged)
		})
	}
}

// ideally this would be const...
var (
	allResponseTypes = []string{"code", "token", "id_token", "code token", "code id_token", "token id_token", "code token id_token"}
	allResponseModes = []string{"query", "fragment", "form_post"}
	allScopes        = []string{"openid", "profile", "offline_access", "name", "given_name", "family_name", "nickname",
		"email", "email_verified", "picture", "created_at", "identities", "phone", "address"}
)

type mockOAuth2Token struct {
	idToken string
}

func (m mockOAuth2Token) GetAccessToken() string {
	return "mock-access-token"
}

func (m mockOAuth2Token) GetRefreshToken() string {
	return "mock-refresh-token"
}

func (m mockOAuth2Token) GetExtra(string) interface{} {
	return m.idToken
}

type claims struct {
	groups []string
	name   string
	email  string
	uid    string
}

type rawOIDCClaims string

func (c rawOIDCClaims) Claims(v any) error {
	return json.Unmarshal([]byte(c), v)
}

func TestMissingOIDCIdentifier(t *testing.T) {
	user, _, err := (&backendImpl{}).extractExternalClaims(rawOIDCClaims(`{}`))
	require.ErrorIs(t, err, errox.NoCredentials)
	assert.ErrorContains(t, err, "neither a subject nor an email")
	assert.Nil(t, user)
}

func TestOIDCSubjectClaimName(t *testing.T) {
	backend := &backendImpl{}
	for name, tc := range map[string]struct {
		payload rawOIDCClaims
		subject string
	}{
		"uppercase only": {`{"SUB":"User"}`, "User"},
		"mixed case":     {`{"sUb":"User","email":"user@example.com"}`, "User"},
		"last spelling":  {`{"sub":"user","SUB":"other","extra":{"roles":["reader"]}}`, "other"},
		"last exact key": {`{"sub":"first","sub":"last"}`, "last"},
		"last null":      {`{"sub":"first","sub":null,"email":"user@example.com"}`, "first"},
	} {
		t.Run(name, func(t *testing.T) {
			user, rawClaims, err := backend.extractExternalClaims(tc.payload)
			require.NoError(t, err)
			assert.Equal(t, tc.subject, user.UserID)
			assert.JSONEq(t, string(tc.payload), rawClaims)
		})
	}
	_, _, err := backend.extractExternalClaims(rawOIDCClaims(`{"sub":7,"email":"user@example.com"}`))
	require.ErrorIs(t, err, errox.NoCredentials)
}

func TestOIDCEmailFallback(t *testing.T) {
	const email = "user@example.com"
	f := NewFactory("/callback").(*factory)
	backend := &backendImpl{
		noncePool: f.noncePool, idTokenVerifier: mockVerifier{},
		responseMode:  "form_post",
		responseTypes: set.NewFrozenStringSet("id_token", "token"),
		provider: &informedProvider{oidcProvider: &mockOIDCProvider{
			t: t, userInfoAssertAccessToken: "mock-access-token",
			claimsFromUserInfoEndpoint: claims{email: email},
		}},
	}
	nonce, err := backend.noncePool.IssueNonce()
	require.NoError(t, err)
	for name, authenticate := range map[string]func() (*authproviders.AuthResponse, error){
		"ID token only": func() (*authproviders.AuthResponse, error) {
			response, _, err := backend.ExchangeToken(t.Context(), claims{email: email}.serialize(nonce), "")
			return response, err
		},
		"UserInfo only": func() (*authproviders.AuthResponse, error) {
			response, _, err := backend.ExchangeToken(t.Context(), "#access_token=mock-access-token", "")
			return response, err
		},
		"HTTP callback": func() (*authproviders.AuthResponse, error) {
			req := &http.Request{Method: http.MethodPost, Form: url.Values{"access_token": {"mock-access-token"}}}
			return backend.ProcessHTTPRequest(nil, req)
		},
		"access token refresh": func() (*authproviders.AuthResponse, error) {
			return backend.RefreshAccessToken(t.Context(), authproviders.RefreshTokenData{
				RefreshTokenType: "access_token", RefreshToken: "mock-access-token",
			})
		},
	} {
		t.Run(name, func(t *testing.T) {
			response, err := authenticate()
			require.NoError(t, err)
			assert.Equal(t, email, response.Claims.UserID)
			assert.Equal(t, []string{email}, response.Claims.Attributes[authproviders.UseridAttribute])
		})
	}
}

func exchangeTestTokens(t *testing.T, responseTypes []string, tokenClaims, userInfoClaims claims) (*authproviders.AuthResponse, error) {
	t.Helper()
	pool := NewFactory("/callback").(*factory).noncePool
	nonce, err := pool.IssueNonce()
	require.NoError(t, err)
	idToken := tokenClaims.serialize(nonce)
	backend := &backendImpl{
		responseTypes:   set.NewFrozenStringSet(responseTypes...),
		noncePool:       pool,
		idTokenVerifier: mockVerifier{},
		oauthExchange: func(context.Context, *oauth2.Config, string) (oauth2Token, error) {
			return mockOAuth2Token{idToken: idToken}, nil
		},
		provider: &informedProvider{oidcProvider: &mockOIDCProvider{
			t: t, userInfoAssertAccessToken: "mock-access-token", claimsFromUserInfoEndpoint: userInfoClaims,
		}},
	}
	values := url.Values{"code": {"mock-code"}, "id_token": {idToken}, "access_token": {"mock-access-token"}}
	resp, _, err := backend.ExchangeToken(t.Context(), "#"+values.Encode(), "")
	return resp, err
}

func TestUserInfoSubjectBinding(t *testing.T) {
	const email = "user@example.com"
	for name, tc := range map[string]struct {
		responseTypes  []string
		idSub, infoSub string
		infoGroups     []string
		wantError      bool
	}{
		"matching subjects enrich groups":                          {[]string{"id_token"}, "User", "User", []string{"team"}, false},
		"group enrichment is case sensitive":                       {[]string{"id_token"}, "User", "user", []string{"team"}, true},
		"same email cannot bind two missing subjects":              {[]string{"id_token"}, "", "", []string{"team"}, true},
		"unused UserInfo leaves ID token fallback available":       {[]string{"code"}, "", "", nil, false},
		"implicit access token cannot hide group subject mismatch": {[]string{"id_token", "token"}, "user", "other", []string{"team"}, true},
		"implicit flow cannot select by email":                     {[]string{"id_token", "token"}, email, "", nil, true},
		"hybrid flow cannot bind email to subject":                 {[]string{"code", "token"}, "", email, []string{"team"}, true},
	} {
		t.Run(name, func(t *testing.T) {
			response, err := exchangeTestTokens(t, tc.responseTypes, claims{uid: tc.idSub, email: email},
				claims{uid: tc.infoSub, email: email, groups: tc.infoGroups})
			if tc.wantError {
				require.ErrorIs(t, err, errSubjectMismatch)
				assert.ErrorIs(t, err, errox.NoCredentials)
				assert.Nil(t, response)
				return
			}
			require.NoError(t, err)
			if tc.idSub == "" {
				assert.Equal(t, email, response.Claims.UserID)
			} else {
				assert.Equal(t, tc.idSub, response.Claims.UserID)
			}
			assert.Equal(t, tc.infoGroups, response.Claims.Attributes[authproviders.GroupsAttribute])
		})
	}
}

func (c claims) serialize(nonce string) string {
	return strings.Join([]string{c.name, c.email, c.uid, nonce}, ":")
}

type wantBackend struct {
	responseMode    string
	responseTypes   []string
	config          map[string]string
	baseOauthConfig *oauth2.Config
}

type responseValueProvider interface {
	serialize(nonce string) string
}

type literalValue struct {
	value string
}

func (v literalValue) serialize(string) string {
	return v.value
}

func TestHybridFlowCodeFallback(t *testing.T) {
	const accessToken = "mock-access-token"
	for name, tc := range map[string]struct {
		code          string
		exchangeErr   error
		userInfoFails bool
	}{
		"missing code":           {},
		"rejected code":          {code: "mock-code", exchangeErr: errors.New("invalid_grant")},
		"token endpoint timeout": {code: "mock-code", exchangeErr: context.DeadlineExceeded},
		"both credentials fail":  {code: "mock-code", exchangeErr: context.DeadlineExceeded, userInfoFails: true},
	} {
		t.Run(name, func(t *testing.T) {
			backend := &backendImpl{
				responseTypes: set.NewFrozenStringSet("code", "token"),
				provider: &informedProvider{oidcProvider: &mockOIDCProvider{
					t: t, userInfoAssertAccessToken: accessToken, claimsFromUserInfoEndpoint: claims{uid: "user"},
					userInfoShouldFail: tc.userInfoFails,
				}},
				oauthExchange: func(_ context.Context, _ *oauth2.Config, code string) (oauth2Token, error) {
					require.NotEmpty(t, code)
					return nil, tc.exchangeErr
				},
			}
			resp, err := backend.processIDPResponse(t.Context(), url.Values{"code": {tc.code}, "access_token": {accessToken}})
			if tc.userInfoFails {
				require.ErrorIs(t, err, tc.exchangeErr)
				assert.Nil(t, resp)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, "user", resp.Claims.UserID)
		})
	}
}

func TestAccessTokenFallbackForMissingOIDCIdentifier(t *testing.T) {
	for name, responseType := range map[string]string{
		"ID token from code exchange": "code",
		"ID token from callback":      "id_token",
	} {
		t.Run(name, func(t *testing.T) {
			resp, err := exchangeTestTokens(t, []string{responseType, "token"}, claims{}, claims{uid: "user"})
			require.NoError(t, err)
			assert.Equal(t, "user", resp.Claims.UserID)
		})
	}
}

func TestHybridFlowCodeNonceFailure(t *testing.T) {
	backend := &backendImpl{
		responseTypes:   set.NewFrozenStringSet("code", "token"),
		idTokenVerifier: mockVerifier{},
		noncePool:       NewFactory("/callback").(*factory).noncePool,
		oauthExchange: func(context.Context, *oauth2.Config, string) (oauth2Token, error) {
			return mockOAuth2Token{idToken: claims{uid: "user"}.serialize("unknown-nonce")}, nil
		},
		provider: &informedProvider{oidcProvider: &mockOIDCProvider{
			t: t, userInfoAssertAccessToken: "mock-access-token", claimsFromUserInfoEndpoint: claims{uid: "user"},
		}},
	}
	resp, err := backend.processIDPResponse(t.Context(), url.Values{"code": {"mock-code"}, "access_token": {"mock-access-token"}})
	require.ErrorIs(t, err, errNonceVerificationFailed)
	assert.ErrorIs(t, err, errox.NoCredentials)
	assert.Nil(t, resp)
}

func TestHybridFlowIDTokenAfterExchangeTimeout(t *testing.T) {
	f := NewFactory("/callback").(*factory)
	nonce, err := f.noncePool.IssueNonce()
	require.NoError(t, err)
	backend := &backendImpl{
		responseTypes:   set.NewFrozenStringSet("code", "id_token"),
		noncePool:       f.noncePool,
		idTokenVerifier: mockVerifier{},
		oauthExchange: func(context.Context, *oauth2.Config, string) (oauth2Token, error) {
			return nil, context.DeadlineExceeded
		},
	}
	values := url.Values{"code": {"mock-code"}, "id_token": {claims{uid: "user"}.serialize(nonce)}}
	resp, err := backend.processIDPResponse(t.Context(), values)
	require.NoError(t, err)
	assert.Equal(t, "user", resp.Claims.UserID)
	resp, err = backend.processIDPResponse(t.Context(), values)
	require.ErrorIs(t, err, errNonceVerificationFailed)
	assert.ErrorIs(t, err, errox.NoCredentials)
	assert.Nil(t, resp)
}

func TestBackend(t *testing.T) {
	const mockAccessToken = "mock-access-token"
	const mockAuthorizationCode = "mock-authz-code"
	transientError := errors.New("simulated transient error")

	// Claims supplied by the method which is supposed to be selected by the given test case
	suppliedClaims := claims{
		uid:   "mock-uid",
		name:  "Mock Name",
		email: "mock@e-mail.com",
	}
	// Claims supplied by the method which is supposed to NOT be selected by the given test case
	alternativeSuppliedClaims := claims{
		uid:   suppliedClaims.uid,
		name:  "Mock Name2",
		email: "mock2@e-mail.com",
	}
	// The claims expected to be returned in the AuthResponse from processIDPResponse
	wantProcessIDPResponseAuthResponseClaims := tokens.ExternalUserClaim{
		UserID:   suppliedClaims.uid,
		FullName: suppliedClaims.name,
		Email:    suppliedClaims.email,
		Attributes: map[string][]string{
			authproviders.EmailAttribute:  {suppliedClaims.email},
			authproviders.NameAttribute:   {suppliedClaims.name},
			authproviders.UseridAttribute: {suppliedClaims.uid},
		},
	}

	tests := map[string]struct {
		config                      map[string]string
		oidcProvider                oidcProvider
		wantBackend                 *wantBackend
		wantBackendErr              error
		issueNonce                  bool
		idpResponseTemplate         map[string]responseValueProvider
		exchangedTokenClaims        *claims
		wantProcessIDPResponseError string
		assertInsecureClient        bool
	}{
		"no client id": {
			config: map[string]string{
				ClientIDConfigKey:     "",
				ClientSecretConfigKey: "testsecret",
				IssuerConfigKey:       "some-issuer",
				ModeConfigKey:         "post",
			},
			wantBackendErr: errNoClientIDProvided,
		},
		"bad issuer": {
			config: map[string]string{
				ClientIDConfigKey:     "testclientid",
				ClientSecretConfigKey: "testsecret",
				IssuerConfigKey:       "",
				ModeConfigKey:         "post",
			},
			wantBackendErr: endpoint.ErrNoIssuerProvided,
		},
		"transient backend error": {
			config: map[string]string{
				ClientIDConfigKey:     "testclientid",
				ClientSecretConfigKey: "testsecret",
				IssuerConfigKey:       "test-issuer",
				ModeConfigKey:         "post",
			},
			oidcProvider:   nil,
			wantBackendErr: transientError,
		},
		"no client secret and no confirmation": {
			config: map[string]string{
				ClientIDConfigKey:            "testclientid",
				ClientSecretConfigKey:        "",
				DontUseClientSecretConfigKey: "false",
				IssuerConfigKey:              "test-issuer",
				ModeConfigKey:                "post",
			},
			oidcProvider: &mockOIDCProvider{
				responseTypesSupported: allResponseTypes,
				responseModesSupported: allResponseModes,
			},
			wantBackendErr: errPleaseSpecifyClientSecret,
		},
		"no client secret and no confirmation in query mode": {
			config: map[string]string{
				ClientIDConfigKey:            "testclientid",
				ClientSecretConfigKey:        "",
				DontUseClientSecretConfigKey: "false",
				IssuerConfigKey:              "test-issuer",
				ModeConfigKey:                "query",
			},
			oidcProvider: &mockOIDCProvider{
				responseTypesSupported: allResponseTypes,
				responseModesSupported: allResponseModes,
			},
			wantBackendErr: errQueryWithoutClientSecret,
		},
		"insecure client mode form post": {
			config: map[string]string{
				ClientIDConfigKey:     "testclientid",
				ClientSecretConfigKey: "testsecret",
				IssuerConfigKey:       "https+insecure://test-issuer",
				ModeConfigKey:         "post",
			},
			oidcProvider: &mockOIDCProvider{
				responseTypesSupported:     allResponseTypes,
				responseModesSupported:     allResponseModes,
				userInfoAssertAccessToken:  mockAccessToken,
				claimsFromUserInfoEndpoint: suppliedClaims,
			},
			assertInsecureClient: true,
			wantBackend: &wantBackend{
				responseMode:  "form_post",
				responseTypes: []string{"code"},
				config: map[string]string{
					ClientIDConfigKey:     "testclientid",
					ClientSecretConfigKey: "testsecret",
					IssuerConfigKey:       "https+insecure://test-issuer",
					ModeConfigKey:         "post",
				},
			},
			issueNonce: true,
			idpResponseTemplate: map[string]responseValueProvider{
				"code": literalValue{mockAuthorizationCode},
			},
			exchangedTokenClaims: &suppliedClaims,
		},
		"mode form post": {
			config: map[string]string{
				ClientIDConfigKey:     "testclientid",
				ClientSecretConfigKey: "testsecret",
				IssuerConfigKey:       "https://test-issuer",
				ModeConfigKey:         "post",
			},
			oidcProvider: &mockOIDCProvider{
				responseTypesSupported:     allResponseTypes,
				responseModesSupported:     allResponseModes,
				userInfoAssertAccessToken:  mockAccessToken,
				claimsFromUserInfoEndpoint: suppliedClaims,
			},
			wantBackend: &wantBackend{
				responseMode:  "form_post",
				responseTypes: []string{"code"},
				config: map[string]string{
					ClientIDConfigKey:     "testclientid",
					ClientSecretConfigKey: "testsecret",
					IssuerConfigKey:       "https://test-issuer",
					ModeConfigKey:         "post",
				},
			},
			issueNonce: true,
			idpResponseTemplate: map[string]responseValueProvider{
				"code": literalValue{mockAuthorizationCode},
			},
			exchangedTokenClaims: &suppliedClaims,
		},
		"mode form post and mismatching idp response": {
			config: map[string]string{
				ClientIDConfigKey:     "testclientid",
				ClientSecretConfigKey: "testsecret",
				IssuerConfigKey:       "https://test-issuer",
				ModeConfigKey:         "post",
			},
			oidcProvider: &mockOIDCProvider{
				responseTypesSupported: []string{"code"},
				responseModesSupported: allResponseModes,
			},
			wantBackend: &wantBackend{
				responseMode:  "form_post",
				responseTypes: []string{"code"},
				config: map[string]string{
					ClientIDConfigKey:     "testclientid",
					ClientSecretConfigKey: "testsecret",
					IssuerConfigKey:       "https://test-issuer",
					ModeConfigKey:         "post",
				},
			},
			issueNonce: true,
			idpResponseTemplate: map[string]responseValueProvider{
				"access_token": literalValue{mockAccessToken},
			},
			wantProcessIDPResponseError: "1 error occurred:\n\t* 'code' field not found in response data\n\n",
		},
		"mode form post with bad nonce": {
			config: map[string]string{
				ClientIDConfigKey:     "testclientid",
				ClientSecretConfigKey: "testsecret",
				IssuerConfigKey:       "https://test-issuer",
				ModeConfigKey:         "post",
			},
			oidcProvider: &mockOIDCProvider{
				responseTypesSupported: allResponseTypes,
				responseModesSupported: allResponseModes,
			},
			wantBackend: &wantBackend{
				responseMode:  "form_post",
				responseTypes: []string{"code"},
				config: map[string]string{
					ClientIDConfigKey:     "testclientid",
					ClientSecretConfigKey: "testsecret",
					IssuerConfigKey:       "https://test-issuer",
					ModeConfigKey:         "post",
				},
			},
			issueNonce: false,
			idpResponseTemplate: map[string]responseValueProvider{
				"code": literalValue{mockAuthorizationCode},
			},
			exchangedTokenClaims:        &suppliedClaims,
			wantProcessIDPResponseError: "1 error occurred:\n\t* failed to authenticate with ID token: verifying ID token: nonce verification failed for ID token\n\n",
		},
		"mode query": {
			config: map[string]string{
				ClientIDConfigKey:     "testclientid",
				ClientSecretConfigKey: "testsecret",
				IssuerConfigKey:       "test-issuer",
				ModeConfigKey:         "query",
			},
			oidcProvider: &mockOIDCProvider{
				responseTypesSupported:     allResponseTypes,
				responseModesSupported:     allResponseModes,
				userInfoAssertAccessToken:  mockAccessToken,
				claimsFromUserInfoEndpoint: suppliedClaims,
			},
			wantBackend: &wantBackend{
				responseMode:  "query",
				responseTypes: []string{"code"},
				config: map[string]string{
					ClientIDConfigKey:     "testclientid",
					ClientSecretConfigKey: "testsecret",
					IssuerConfigKey:       "https://test-issuer",
					ModeConfigKey:         "query",
				},
			},
			issueNonce: true,
			idpResponseTemplate: map[string]responseValueProvider{
				"code": literalValue{mockAuthorizationCode},
			},
			exchangedTokenClaims: &suppliedClaims,
		},
		"mode fragment with access_token only": {
			config: map[string]string{
				ClientIDConfigKey:     "testclientid",
				ClientSecretConfigKey: "testsecret",
				IssuerConfigKey:       "https://test-issuer",
				ModeConfigKey:         "fragment",
			},
			oidcProvider: &mockOIDCProvider{
				responseTypesSupported:     allResponseTypes,
				responseModesSupported:     allResponseModes,
				claimsFromUserInfoEndpoint: suppliedClaims,
				userInfoAssertAccessToken:  mockAccessToken,
			},
			wantBackend: &wantBackend{
				responseMode:  "fragment",
				responseTypes: []string{"token", "id_token"},
				config: map[string]string{
					ClientIDConfigKey:     "testclientid",
					ClientSecretConfigKey: "testsecret",
					IssuerConfigKey:       "https://test-issuer",
					ModeConfigKey:         "fragment",
				},
			},
			idpResponseTemplate: map[string]responseValueProvider{
				"access_token": literalValue{mockAccessToken},
			},
		},
		"mode fragment with access_token only fails on userinfo endpoint failure": {
			config: map[string]string{
				ClientIDConfigKey:     "testclientid",
				ClientSecretConfigKey: "testsecret",
				IssuerConfigKey:       "https://test-issuer",
				ModeConfigKey:         "fragment",
			},
			oidcProvider: &mockOIDCProvider{
				responseTypesSupported:     allResponseTypes,
				responseModesSupported:     allResponseModes,
				claimsFromUserInfoEndpoint: suppliedClaims,
				userInfoAssertAccessToken:  mockAccessToken,
				userInfoShouldFail:         true,
			},
			wantBackend: &wantBackend{
				responseMode:  "fragment",
				responseTypes: []string{"token", "id_token"},
				config: map[string]string{
					ClientIDConfigKey:     "testclientid",
					ClientSecretConfigKey: "testsecret",
					IssuerConfigKey:       "https://test-issuer",
					ModeConfigKey:         "fragment",
				},
			},
			idpResponseTemplate: map[string]responseValueProvider{
				"access_token": literalValue{mockAccessToken},
			},
			wantProcessIDPResponseError: "2 errors occurred:\n\t* failed to authenticate with access token: fetching userinfo claims: fetching userinfo claims: simulated UserInfo endpoint failure\n\t* no id_token field found in response\n\n",
		},
		"mode fragment with id_token only": {
			config: map[string]string{
				ClientIDConfigKey:     "testclientid",
				ClientSecretConfigKey: "testsecret",
				IssuerConfigKey:       "test-issuer",
				ModeConfigKey:         "fragment",
			},
			oidcProvider: &mockOIDCProvider{
				responseTypesSupported: allResponseTypes,
				responseModesSupported: allResponseModes,
			},
			wantBackend: &wantBackend{
				responseMode:  "fragment",
				responseTypes: []string{"token", "id_token"},
			},
			issueNonce: true,
			idpResponseTemplate: map[string]responseValueProvider{
				"id_token": suppliedClaims,
			},
		},
		"mode fragment with id_token only and bad nonce": {
			config: map[string]string{
				ClientIDConfigKey:     "testclientid",
				ClientSecretConfigKey: "testsecret",
				IssuerConfigKey:       "test-issuer",
				ModeConfigKey:         "fragment",
			},
			oidcProvider: &mockOIDCProvider{
				responseTypesSupported: allResponseTypes,
				responseModesSupported: allResponseModes,
			},
			wantBackend: &wantBackend{
				responseMode:  "fragment",
				responseTypes: []string{"token", "id_token"},
			},
			issueNonce: false,
			idpResponseTemplate: map[string]responseValueProvider{
				"id_token": suppliedClaims,
			},
			wantProcessIDPResponseError: "failed to authenticate with ID token: verifying ID token: nonce verification failed for ID token",
		},
		"mode fragment with both token and id_token": {
			config: map[string]string{
				ClientIDConfigKey:     "testclientid",
				ClientSecretConfigKey: "testsecret",
				IssuerConfigKey:       "test-issuer",
				ModeConfigKey:         "fragment",
			},
			oidcProvider: &mockOIDCProvider{
				responseTypesSupported:     allResponseTypes,
				responseModesSupported:     allResponseModes,
				claimsFromUserInfoEndpoint: suppliedClaims,
				userInfoAssertAccessToken:  mockAccessToken,
			},
			wantBackend: &wantBackend{
				responseMode:  "fragment",
				responseTypes: []string{"token", "id_token"},
			},
			issueNonce: true,
			idpResponseTemplate: map[string]responseValueProvider{
				"id_token":     alternativeSuppliedClaims,
				"access_token": literalValue{mockAccessToken},
			},
		},
		"mode fragment with both token and id_token and invalid expires_in": {
			config: map[string]string{
				ClientIDConfigKey:     "testclientid",
				ClientSecretConfigKey: "testsecret",
				IssuerConfigKey:       "test-issuer",
				ModeConfigKey:         "fragment",
			},
			oidcProvider: &mockOIDCProvider{
				responseTypesSupported:     allResponseTypes,
				responseModesSupported:     allResponseModes,
				claimsFromUserInfoEndpoint: suppliedClaims,
				userInfoAssertAccessToken:  mockAccessToken,
			},
			wantBackend: &wantBackend{
				responseMode:  "fragment",
				responseTypes: []string{"token", "id_token"},
			},
			issueNonce: true,
			idpResponseTemplate: map[string]responseValueProvider{
				"id_token":     alternativeSuppliedClaims,
				"access_token": literalValue{mockAccessToken},
				"expires_in":   literalValue{"garbage"},
			},
		},
		"mode fragment with both token and id_token and long expires_in": {
			config: map[string]string{
				ClientIDConfigKey:     "testclientid",
				ClientSecretConfigKey: "testsecret",
				IssuerConfigKey:       "test-issuer",
				ModeConfigKey:         "fragment",
			},
			oidcProvider: &mockOIDCProvider{
				responseTypesSupported:     allResponseTypes,
				responseModesSupported:     allResponseModes,
				claimsFromUserInfoEndpoint: suppliedClaims,
				userInfoAssertAccessToken:  mockAccessToken,
			},
			wantBackend: &wantBackend{
				responseMode:  "fragment",
				responseTypes: []string{"token", "id_token"},
			},
			issueNonce: true,
			idpResponseTemplate: map[string]responseValueProvider{
				"id_token":     alternativeSuppliedClaims,
				"access_token": literalValue{mockAccessToken},
				"expires_in":   literalValue{"604800"}, // a week
			},
		},
		"mode fragment with both token and id_token and short expires_in": {
			config: map[string]string{
				ClientIDConfigKey:     "testclientid",
				ClientSecretConfigKey: "testsecret",
				IssuerConfigKey:       "test-issuer",
				ModeConfigKey:         "fragment",
			},
			oidcProvider: &mockOIDCProvider{
				responseTypesSupported:     allResponseTypes,
				responseModesSupported:     allResponseModes,
				claimsFromUserInfoEndpoint: alternativeSuppliedClaims,
				userInfoAssertAccessToken:  mockAccessToken,
			},
			wantBackend: &wantBackend{
				responseMode:  "fragment",
				responseTypes: []string{"token", "id_token"},
			},
			issueNonce: true,
			idpResponseTemplate: map[string]responseValueProvider{
				"id_token":     suppliedClaims,
				"access_token": literalValue{mockAccessToken},
				"expires_in":   literalValue{"20"},
			},
		},
		"extra scopes requested": {
			config: map[string]string{
				ClientIDConfigKey:     "testclientid",
				ClientSecretConfigKey: "testsecret",
				IssuerConfigKey:       "https://test-issuer",
				ModeConfigKey:         "post",
				ExtraScopesConfigKey:  "groups roles",
			},
			oidcProvider: &mockOIDCProvider{
				responseTypesSupported:     allResponseTypes,
				responseModesSupported:     allResponseModes,
				userInfoAssertAccessToken:  mockAccessToken,
				claimsFromUserInfoEndpoint: suppliedClaims,
			},
			wantBackend: &wantBackend{
				responseMode:  "form_post",
				responseTypes: []string{"code"},
				config: map[string]string{
					ClientIDConfigKey:     "testclientid",
					ClientSecretConfigKey: "testsecret",
					IssuerConfigKey:       "https://test-issuer",
					ModeConfigKey:         "post",
					ExtraScopesConfigKey:  "groups roles",
				},
				baseOauthConfig: &oauth2.Config{
					ClientID:     "testclientid",
					ClientSecret: "testsecret",
					Endpoint: oauth2.Endpoint{
						AuthURL:  "fake-auth-url",
						TokenURL: "fake-token-url", // #nosec G101 -- Test data
					},
					Scopes: []string{"openid", "profile", "email", "offline_access", "groups", "roles"},
				},
			},
			issueNonce: true,
			idpResponseTemplate: map[string]responseValueProvider{
				"code": literalValue{mockAuthorizationCode},
			},
			exchangedTokenClaims: &suppliedClaims,
		},
		"mode fragment with both token and id_token, and userinfo endpoint failure": {
			config: map[string]string{
				ClientIDConfigKey:     "testclientid",
				ClientSecretConfigKey: "testsecret",
				IssuerConfigKey:       "test-issuer",
				ModeConfigKey:         "fragment",
			},
			oidcProvider: &mockOIDCProvider{
				responseTypesSupported:     allResponseTypes,
				responseModesSupported:     allResponseModes,
				claimsFromUserInfoEndpoint: alternativeSuppliedClaims,
				userInfoAssertAccessToken:  mockAccessToken,
				userInfoShouldFail:         true,
			},
			wantBackend: &wantBackend{
				responseMode:  "fragment",
				responseTypes: []string{"token", "id_token"},
			},
			issueNonce: true,
			idpResponseTemplate: map[string]responseValueProvider{
				"id_token":     suppliedClaims,
				"access_token": literalValue{mockAccessToken},
			},
			wantProcessIDPResponseError: "2 errors occurred:\n\t* failed to authenticate with access token: fetching userinfo claims: fetching userinfo claims: simulated UserInfo endpoint failure\n\t* failed to authenticate with ID token: fetching userinfo claims: fetching userinfo claims: simulated UserInfo endpoint failure\n\n",
		},
		"legacy no mode setting, equal to fragment, with access token only": {
			config: map[string]string{
				ClientIDConfigKey:     "testclientid",
				ClientSecretConfigKey: "testsecret",
				IssuerConfigKey:       "test-issuer",
				ModeConfigKey:         "",
			},
			oidcProvider: &mockOIDCProvider{
				responseTypesSupported:     allResponseTypes,
				responseModesSupported:     allResponseModes,
				claimsFromUserInfoEndpoint: suppliedClaims,
				userInfoAssertAccessToken:  mockAccessToken,
			},
			wantBackend: &wantBackend{
				responseMode:  "fragment",
				responseTypes: []string{"token", "id_token"},
				config: map[string]string{
					ClientIDConfigKey:     "testclientid",
					ClientSecretConfigKey: "testsecret",
					IssuerConfigKey:       "https://test-issuer",
					ModeConfigKey:         "fragment",
				},
			},
			idpResponseTemplate: map[string]responseValueProvider{
				"access_token": literalValue{mockAccessToken},
			},
		},
		"mode auto, error due to no response types": {
			config: map[string]string{
				ClientIDConfigKey:     "testclientid",
				ClientSecretConfigKey: "testsecret",
				IssuerConfigKey:       "test-issuer",
				ModeConfigKey:         "auto",
			},
			oidcProvider: &mockOIDCProvider{
				responseTypesSupported: []string{"code"},
				responseModesSupported: []string{"blah"},
			},
			wantBackendErr: errors.New("automatically determining response mode: could not determine a suitable response mode, supported modes are: blah"),
		},
		"mode auto, with client secret, form post mode result": {
			config: map[string]string{
				ClientIDConfigKey:     "testclientid",
				ClientSecretConfigKey: "testsecret",
				IssuerConfigKey:       "test-issuer",
				ModeConfigKey:         "auto",
			},
			oidcProvider: &mockOIDCProvider{
				responseTypesSupported:     allResponseTypes,
				responseModesSupported:     allResponseModes,
				userInfoAssertAccessToken:  mockAccessToken,
				claimsFromUserInfoEndpoint: suppliedClaims,
			},
			wantBackend: &wantBackend{
				responseMode:  "form_post",
				responseTypes: []string{"code"},
				config: map[string]string{
					ClientIDConfigKey:     "testclientid",
					ClientSecretConfigKey: "testsecret",
					IssuerConfigKey:       "https://test-issuer",
					ModeConfigKey:         "post",
				},
			},
			issueNonce: true,
			idpResponseTemplate: map[string]responseValueProvider{
				"code": literalValue{mockAuthorizationCode},
			},
			exchangedTokenClaims: &suppliedClaims,
		},
		"mode auto, with client secret, non-code and non-post mode result": {
			config: map[string]string{
				ClientIDConfigKey:     "testclientid",
				ClientSecretConfigKey: "testsecret",
				IssuerConfigKey:       "test-issuer",
				ModeConfigKey:         "auto",
			},
			oidcProvider: &mockOIDCProvider{
				responseTypesSupported:     []string{"token", "id_token", "token id_token"},
				responseModesSupported:     []string{"query", "fragment"},
				claimsFromUserInfoEndpoint: suppliedClaims,
				userInfoAssertAccessToken:  mockAccessToken,
			},
			wantBackend: &wantBackend{
				responseMode:  "fragment",
				responseTypes: []string{"token", "id_token"},
				config: map[string]string{
					ClientIDConfigKey:     "testclientid",
					ClientSecretConfigKey: "testsecret",
					IssuerConfigKey:       "https://test-issuer",
					ModeConfigKey:         "fragment",
				},
			},
			idpResponseTemplate: map[string]responseValueProvider{
				"access_token": literalValue{mockAccessToken},
			},
		},
		"mode auto, with client secret, code with non-post mode result": {
			config: map[string]string{
				ClientIDConfigKey:     "testclientid",
				ClientSecretConfigKey: "testsecret",
				IssuerConfigKey:       "test-issuer",
				ModeConfigKey:         "auto",
			},
			oidcProvider: &mockOIDCProvider{
				responseTypesSupported:     []string{"code", "token", "id_token", "token id_token"},
				responseModesSupported:     []string{"query", "fragment"},
				claimsFromUserInfoEndpoint: suppliedClaims,
				userInfoAssertAccessToken:  mockAccessToken,
			},
			wantBackend: &wantBackend{
				responseMode:  "query",
				responseTypes: []string{"code"},
				config: map[string]string{
					ClientIDConfigKey:     "testclientid",
					ClientSecretConfigKey: "testsecret",
					IssuerConfigKey:       "https://test-issuer",
					ModeConfigKey:         "query",
				},
				baseOauthConfig: &oauth2.Config{
					ClientID:     "testclientid",
					ClientSecret: "testsecret",
					// #nosec G101 -- test data
					Endpoint: oauth2.Endpoint{
						AuthURL:  "fake-auth-url",
						TokenURL: "fake-token-url",
					},
					RedirectURL: "",
					Scopes:      []string{"openid", "profile", "email", "offline_access"},
				},
			},
			issueNonce: true,
			idpResponseTemplate: map[string]responseValueProvider{
				"code": literalValue{mockAuthorizationCode},
			},
			exchangedTokenClaims: &suppliedClaims,
		},
		"mode auto, no client secret": {
			config: map[string]string{
				ClientIDConfigKey:            "testclientid",
				ClientSecretConfigKey:        "",
				DontUseClientSecretConfigKey: "true",
				IssuerConfigKey:              "https://test-issuer",
				ModeConfigKey:                "",
			},
			oidcProvider: &mockOIDCProvider{
				responseTypesSupported:     allResponseTypes,
				responseModesSupported:     allResponseModes,
				claimsFromUserInfoEndpoint: suppliedClaims,
				userInfoAssertAccessToken:  mockAccessToken,
			},
			wantBackend: &wantBackend{
				responseMode:  "fragment",
				responseTypes: []string{"token", "id_token"},
			},
			idpResponseTemplate: map[string]responseValueProvider{
				"access_token": literalValue{mockAccessToken},
			},
		},
		"mode auto, with client secret, disable offline_access scope": {
			config: map[string]string{
				ClientIDConfigKey:                  "testclientid",
				ClientSecretConfigKey:              "testsecret",
				IssuerConfigKey:                    "https://test-issuer",
				ModeConfigKey:                      "",
				DisableOfflineAccessScopeConfigKey: "true",
			},
			oidcProvider: &mockOIDCProvider{
				responseTypesSupported:     allResponseTypes,
				responseModesSupported:     allResponseModes,
				claimsFromUserInfoEndpoint: suppliedClaims,
				userInfoAssertAccessToken:  mockAccessToken,
			},
			wantBackend: &wantBackend{
				responseMode:  "fragment",
				responseTypes: []string{"token", "id_token"},
				baseOauthConfig: &oauth2.Config{
					ClientID:     "testclientid",
					ClientSecret: "testsecret",
					// #nosec G101 -- test data
					Endpoint: oauth2.Endpoint{
						AuthURL:  "fake-auth-url",
						TokenURL: "fake-token-url",
					},
					RedirectURL: "",
					Scopes:      []string{"openid", "profile", "email"},
				},
			},
			idpResponseTemplate: map[string]responseValueProvider{
				"access_token": literalValue{mockAccessToken},
			},
		},
		"unauthorized client error from idp": {
			config: map[string]string{
				ClientIDConfigKey:            "testclientid",
				ClientSecretConfigKey:        "testsecret",
				DontUseClientSecretConfigKey: "true",
				IssuerConfigKey:              "https://test-issuer",
				ModeConfigKey:                "auto",
			},
			oidcProvider: &mockOIDCProvider{
				responseTypesSupported: allResponseTypes,
				responseModesSupported: allResponseModes,
			},
			wantBackend: &wantBackend{
				responseMode:  "form_post",
				responseTypes: []string{"code"},
			},
			idpResponseTemplate: map[string]responseValueProvider{
				// Typical response from KeyCloak when we request implicit or hybrid flow from a confidential-only client config.
				"error":             literalValue{"unauthorized_client"},
				"error_description": literalValue{"Client is not allowed to initiate browser login with given response_type. Implicit flow is disabled for the client."},
			},
			wantProcessIDPResponseError: "Identity provider claims that this authentication provider configuration is not authorized to request an authorization code or access token using this method. " +
				"Additional information from the provider follows. Client is not allowed to initiate browser login with given response_type. Implicit flow is disabled for the client.",
		},
		"error from idp without description": {
			config: map[string]string{
				ClientIDConfigKey:            "testclientid",
				ClientSecretConfigKey:        "testsecret",
				DontUseClientSecretConfigKey: "true",
				IssuerConfigKey:              "https://test-issuer",
				ModeConfigKey:                "auto",
			},
			oidcProvider: &mockOIDCProvider{
				responseTypesSupported: allResponseTypes,
				responseModesSupported: allResponseModes,
			},
			wantBackend: &wantBackend{
				responseMode:  "form_post",
				responseTypes: []string{"code"},
			},
			idpResponseTemplate: map[string]responseValueProvider{
				"error": literalValue{"code1"},
			},
			wantProcessIDPResponseError: "Identity provider returned a \"code1\" error.",
		},
		"error from idp with description": {
			config: map[string]string{
				ClientIDConfigKey:            "testclientid",
				ClientSecretConfigKey:        "testsecret",
				DontUseClientSecretConfigKey: "true",
				IssuerConfigKey:              "https://test-issuer",
				ModeConfigKey:                "auto",
			},
			oidcProvider: &mockOIDCProvider{
				responseTypesSupported: allResponseTypes,
				responseModesSupported: allResponseModes,
			},
			wantBackend: &wantBackend{
				responseMode:  "form_post",
				responseTypes: []string{"code"},
			},
			idpResponseTemplate: map[string]responseValueProvider{
				"error":             literalValue{"code2"},
				"error_description": literalValue{"Blah blah blah."},
			},
			wantProcessIDPResponseError: "Identity provider returned a \"code2\" error. Additional information from the provider follows. Blah blah blah.",
		},
		"nonce verification failed for ID token": {
			config: map[string]string{
				ClientIDConfigKey:     "testclientid",
				ClientSecretConfigKey: "testsecret",
				IssuerConfigKey:       "test-issuer",
				ModeConfigKey:         "fragment",
			},
			oidcProvider: &mockOIDCProvider{
				responseTypesSupported:     allResponseTypes,
				responseModesSupported:     allResponseModes,
				claimsFromUserInfoEndpoint: suppliedClaims,
				userInfoAssertAccessToken:  mockAccessToken,
			},
			wantBackend: &wantBackend{
				responseMode:  "fragment",
				responseTypes: []string{"token", "id_token"},
			},
			issueNonce: false,
			idpResponseTemplate: map[string]responseValueProvider{
				"id_token":     alternativeSuppliedClaims,
				"access_token": literalValue{mockAccessToken},
			},
			wantProcessIDPResponseError: "failed to authenticate with ID token: verifying ID token: nonce verification failed for ID token",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			f := NewFactory("/callback/path").(*factory)

			if tt.oidcProvider != nil {
				tt.oidcProvider.(*mockOIDCProvider).t = t
				f.providerFactoryFunc = func(ctx context.Context, _ string) (oidcProvider, error) {
					client, ok := ctx.Value(oauth2.HTTPClient).(*http.Client)
					assert.True(t, ok, "context passed to provider creation must contain an HTTP client")
					if client.Transport != nil || tt.assertInsecureClient {
						var transport *http.Transport
						switch c := client.Transport.(type) {
						case *http.Transport:
							transport = c
						case *retryablehttp.RoundTripper:
							if c.Client.HTTPClient.Transport != nil {
								transport = c.Client.HTTPClient.Transport.(*http.Transport)
							} else {
								transport = http.DefaultTransport.(*http.Transport)
							}
						}
						assert.Equal(t, tt.assertInsecureClient, transport.TLSClientConfig.InsecureSkipVerify)
					}
					return tt.oidcProvider, nil
				}
			} else {
				f.providerFactoryFunc = func(ctx context.Context, issuer string) (oidcProvider, error) {
					return nil, transientError
				}
			}
			// generate nonce that will be checked when verifying token
			nonce := "forged-nonce"
			if tt.issueNonce {
				var err error
				nonce, err = f.noncePool.IssueNonce()
				assert.NoError(t, err, "generating a nonce failed")
			}
			// provide a mock exchange function if using the token endpoint
			if tt.exchangedTokenClaims != nil {
				f.oauthExchange = func(ctx context.Context, oauthCfg *oauth2.Config, code string) (oauth2Token, error) {
					require.Equal(t, mockAuthorizationCode, code, "unexpected authorization code passed to OAuth2 exchange function")
					return mockOAuth2Token{idToken: tt.exchangedTokenClaims.serialize(nonce)}, nil
				}
			} else {
				f.oauthExchange = func(ctx context.Context, oauthCfg *oauth2.Config, code string) (oauth2Token, error) {
					t.Fatal("exchange function should not be called")
					return nil, nil
				}
			}

			// create backend and perform related assertions
			backendInterface, err := f.CreateBackend(context.TODO(), "abcde-12345", []string{"endpoint1", "endpoint2"}, tt.config, nil)
			gotBackend := backendInterface.(*backendImpl)
			require.Equal(t, fmt.Sprint(tt.wantBackendErr), fmt.Sprint(err), "Unexpected newBackend() error")
			tt.wantBackend.assertMatches(t, gotBackend)
			if gotBackend == nil {
				return
			}

			// call processIDPResponse and perform related assertions
			idpResponseData := url.Values{}
			for name, provider := range tt.idpResponseTemplate {
				idpResponseData[name] = []string{provider.serialize(nonce)}
			}
			authResp, err := gotBackend.processIDPResponse(context.TODO(), idpResponseData)
			if tt.wantProcessIDPResponseError != "" {
				assert.EqualError(t, err, tt.wantProcessIDPResponseError)
			} else {
				require.NoError(t, err, "processIDPResponse returned error")
				assert.Equal(t, &wantProcessIDPResponseAuthResponseClaims, authResp.Claims, "unexpected auth response from processIDPResponse")
			}
		})
	}
}

// assertMatches makes sure the interesting fields of backendImpl returned from code under test match our expectations.
// Unfortunately that struct is too big and complex to just "reflect.DeepEquals" it, so we hand-pick individual fields.
func (want *wantBackend) assertMatches(t *testing.T, got *backendImpl) {
	require.Equalf(t, want == nil, got == nil, "newBackend() backend %v, want %v", got, want)
	if got == nil {
		return
	}
	assert.Equal(t, want.responseMode, got.responseMode, "unexpected responseMode")
	assert.Truef(t, got.responseTypes.Unfreeze().Equal(set.NewStringSet(want.responseTypes...)), "responseTypes got = %v, want %v",
		got.responseTypes.ElementsString(" "),
		want.responseTypes)
	if want.config != nil {
		assert.Equal(t, want.config, got.config, "unexpected config")
	}
	if want.baseOauthConfig != nil {
		assert.Equal(t, *want.baseOauthConfig, got.baseOauthConfig, "unexpected baseOauthConfig")
	}
}

type mockOIDCProvider struct {
	responseTypesSupported     []string
	responseModesSupported     []string
	claimsFromUserInfoEndpoint claims
	userInfoAssertAccessToken  string
	userInfoShouldFail         bool
	t                          *testing.T
}

func (m *mockOIDCProvider) Claims(v *extraDiscoveryInfo) error {
	info := extraDiscoveryInfo{
		ScopesSupported:        allScopes,
		RevocationEndpoint:     "https://sr-dev.auth0.com/oauth/revoke",
		ResponseTypesSupported: m.responseTypesSupported,
		ResponseModesSupported: m.responseModesSupported,
	}
	// test JSON round-trip rather than assign directly
	infoBytes, err := json.Marshal(info)
	require.NoError(m.t, err)
	return json.Unmarshal(infoBytes, v)
}

func (m *mockOIDCProvider) Endpoint() oauth2.Endpoint {
	// #nosec G101 -- test data
	return oauth2.Endpoint{
		AuthURL:  "fake-auth-url",
		TokenURL: "fake-token-url",
	}
}

type mockOIDCUserInfo struct {
	claims claims
}

func (m mockOIDCUserInfo) Claims(v interface{}) error {
	switch u := v.(type) {
	case *userInfoType:
		u.Groups = m.claims.groups
		u.Name = m.claims.name
		u.EMail = m.claims.email
		u.UID = m.claims.uid
	case *map[string]interface{}:
		(*u)["sub"] = m.claims.uid
	default:
		return errors.Errorf("unsupported type %T", v)
	}
	return nil
}

func (m *mockOIDCProvider) UserInfo(_ context.Context, tokenSource oauth2.TokenSource) (oidcUserInfo, error) {
	token, err := tokenSource.Token()
	require.NoError(m.t, err) // our code provides a static token source, which should never fail
	require.Equal(m.t, m.userInfoAssertAccessToken, token.AccessToken)
	if m.userInfoShouldFail {
		return nil, errors.New("simulated UserInfo endpoint failure")
	}
	return mockOIDCUserInfo{claims: m.claimsFromUserInfoEndpoint}, nil
}

func (m *mockOIDCProvider) Verifier(*oidc.Config) oidcIDTokenVerifier {
	return mockVerifier{}
}

type mockVerifier struct {
}

func (m mockVerifier) Verify(_ context.Context, token string) (oidcIDToken, error) {
	// undo claims.serialize
	s := strings.Split(token, ":")
	return mockOIDCToken{name: s[0], email: s[1], uid: s[2], nonce: s[3]}, nil
}

type mockOIDCToken struct {
	name  string
	email string
	uid   string
	nonce string
}

func (m mockOIDCToken) GetNonce() string {
	return m.nonce
}

func (m mockOIDCToken) Claims(v interface{}) error {
	switch u := v.(type) {
	case *userInfoType:
		u.Name = m.name
		u.EMail = m.email
		u.UID = m.uid
	case *map[string]interface{}:
		(*u)["sub"] = m.uid
	default:
		return errors.Errorf("unsupported type %T", v)
	}
	return nil
}

func (m mockOIDCToken) GetExpiry() time.Time {
	return time.Now().Add(time.Minute * 2)
}

// TestCreateBackendRequiresUIEndpoint verifies that the OIDC backend rejects creation
// without a default UI endpoint, and accepts creation with one or more UI endpoints.
func TestCreateBackendRequiresUIEndpoint(t *testing.T) {
	cases := map[string]struct {
		uiEndpoints []string
		hasError    bool
	}{
		"nil UI endpoints": {
			uiEndpoints: nil,
			hasError:    true,
		},
		"no UI endpoints": {
			uiEndpoints: []string{},
			hasError:    true,
		},
		"one UI endpoint": {
			uiEndpoints: []string{"central.example.com:8443"},
		},
		"multiple UI endpoints": {
			uiEndpoints: []string{"central.example.com:8443", "localhost:8080"},
		},
	}

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := NewFactory("/sso").(*factory)
			f.providerFactoryFunc = func(_ context.Context, _ string) (oidcProvider, error) {
				return &mockOIDCProvider{
					t:                      t,
					responseTypesSupported: allResponseTypes,
					responseModesSupported: allResponseModes,
				}, nil
			}

			config := map[string]string{
				ClientIDConfigKey:     "test-client-id",
				ClientSecretConfigKey: "test-client-secret",
				IssuerConfigKey:       "test-issuer",
				ModeConfigKey:         "fragment",
			}

			_, err := f.CreateBackend(context.Background(), "some-id", c.uiEndpoints, config, nil)
			if c.hasError {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}
