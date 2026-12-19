package secrets

import (
	"regexp"
	"testing"

	"github.com/stackrox/rox/pkg/defaults/policies"
	"github.com/stackrox/rox/pkg/env"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMaskBuiltins(t *testing.T) {
	cases := []struct {
		name string
		in   string
		out  string
	}{
		{name: "password equals", in: "mysql --password=secret123", out: "mysql --password=" + RedactedValue},
		{name: "password space", in: "mysql --password secret123", out: "mysql --password " + RedactedValue},
		{name: "quoted token", in: `--token="s3cret value"`, out: "--token=" + RedactedValue},
		{name: "single quoted token", in: "--token 's3cret'", out: "--token " + RedactedValue},
		{name: "api key flag", in: "app --api-key=abcd", out: "app --api-key=" + RedactedValue},
		{name: "uppercase flag", in: "app --PASSWORD=abcd", out: "app --PASSWORD=" + RedactedValue},
		{name: "connection uri", in: "mongodb://user:secret123@db:27017/admin", out: "mongodb://user:" + RedactedValue + "@db:27017/admin"},
		{name: "jdbc uri", in: "jdbc:mysql://user:secret123@db/app", out: "jdbc:mysql://user:" + RedactedValue + "@db/app"},
		{name: "bearer header", in: `curl -H "Authorization: Bearer secret_token_123" https://api.example.com/data`, out: `curl -H "Authorization: Bearer ` + RedactedValue + `" https://api.example.com/data`},
		{name: "api key header", in: `curl -H "x-api-key: myapikey" https://api.example.com`, out: `curl -H "x-api-key: ` + RedactedValue + `" https://api.example.com`},
		{name: "query token", in: "https://api.example.com/data?token=abc123&x=1", out: "https://api.example.com/data?token=" + RedactedValue + "&x=1"},
		{name: "user flag", in: "curl -u alice:s3cret https://example.com", out: "curl -u alice:" + RedactedValue + " https://example.com"},
		{name: "user long flag", in: "--user=alice:s3cret", out: "--user=alice:" + RedactedValue},
		{name: "combined", in: "mysql --password=secret123 mongodb://user:secret123@db", out: "mysql --password=" + RedactedValue + " mongodb://user:" + RedactedValue + "@db"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.out, Mask(tc.in))
			assert.NotContains(t, Mask(tc.in), "secret123")
			assert.NotContains(t, Mask(tc.in), "s3cret")
			assert.NotContains(t, Mask(tc.in), "myapikey")
			assert.NotContains(t, Mask(tc.in), "abc123")
			assert.Equal(t, tc.out, Mask(tc.out))
		})
	}
}

func TestMaskLeavesBenignArguments(t *testing.T) {
	benign := []string{
		"",
		"ls -la /tmp",
		"--help",
		"--password-file=/var/run/secrets/db",
		"--token-file /var/run/token",
		"--tokenizer foo",
		"curl https://example.com/health",
		"curl -v -k -SL https://12.13.14.15:10250",
		"wget https://heapster.kube-system/metrics",
		"nmap -p 80",
		"mysql --port=3306",
		"-update",
		"install nmap",
	}
	for _, args := range benign {
		assert.Equal(t, args, Mask(args), args)
	}
}

func TestMaskConfiguration(t *testing.T) {
	t.Run("disable flags", func(t *testing.T) {
		t.Setenv(env.ProcessArgumentSecretDisabledPatterns.EnvVar(), "flags")
		assert.Equal(t, "mysql --password=secret123", Mask("mysql --password=secret123"))
		assert.Equal(t, "mongodb://user:"+RedactedValue+"@db", Mask("mongodb://user:secret123@db"))
	})

	t.Run("extra regex", func(t *testing.T) {
		t.Setenv(env.ProcessArgumentSecretExtraRegexes.EnvVar(), `-p(\S+)`)
		assert.Equal(t, "mysql -p"+RedactedValue, Mask("mysql -psecret123"))
		assert.Equal(t, "mysql -p 3306", Mask("mysql -p 3306"))
	})

	t.Run("invalid extra regex is ignored", func(t *testing.T) {
		t.Setenv(env.ProcessArgumentSecretExtraRegexes.EnvVar(), `(`)
		assert.Equal(t, "ls", Mask("ls"))
	})
}

func TestMaskedValuesMatchDefaultPolicy(t *testing.T) {
	policyPattern := defaultPolicyPattern(t)
	require.Equal(t, PolicyPattern, policyPattern)
	re := regexp.MustCompile(policyPattern)

	secretArgs := []string{
		"mysql --password=secret123",
		"mysql --password secret123",
		`--token="s3cret value"`,
		"mongodb://user:secret123@db:27017/admin",
		"jdbc:mysql://user:secret123@db/app",
		`curl -H "Authorization: Bearer secret_token_123" https://api.example.com/data`,
		`curl -H "x-api-key: myapikey" https://api.example.com`,
		"https://api.example.com/data?token=abc123&x=1",
		"curl -u alice:s3cret https://example.com",
	}
	for _, args := range secretArgs {
		masked := Mask(args)
		assert.Truef(t, re.MatchString(masked), "masked %q from %q", masked, args)
		assert.Truef(t, re.MatchString(args), "raw %q", args)
	}

	benign := []string{
		"ls -la /tmp",
		"curl -v -k -SL https://12.13.14.15:10250",
		"wget https://heapster.kube-system/metrics",
		"install nmap",
		"--password-file=/var/run/secrets/db",
	}
	for _, args := range benign {
		assert.Falsef(t, re.MatchString(Mask(args)), "benign %q", args)
	}
}

func defaultPolicyPattern(t *testing.T) string {
	t.Helper()
	all, err := policies.DefaultPolicies()
	require.NoError(t, err)
	for _, policy := range all {
		if policy.GetName() != "Secret in Process Argument" {
			continue
		}
		require.Len(t, policy.GetPolicySections(), 1)
		groups := policy.GetPolicySections()[0].GetPolicyGroups()
		require.Len(t, groups, 1)
		require.Equal(t, "Process Arguments", groups[0].GetFieldName())
		values := groups[0].GetValues()
		require.Len(t, values, 1)
		return values[0].GetValue()
	}
	t.Fatal("default policy Secret in Process Argument was not loaded")
	return ""
}
