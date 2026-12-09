package redact

import (
	"slices"
	"strings"
	"testing"
)

// Fake credentials are assembled at run time, so that no complete key shape
// appears in the source for a secret scanner to flag on push.
func fake(prefix, body string, n int) string { return prefix + strings.Repeat(body, n) }

var (
	fakeOpenAI    = fake("sk-"+"proj-", "a1B2c3D4", 6)
	fakeAnthropic = fake("sk-"+"ant-api03-", "Zx9_Yw8-", 8)
	fakeGitHub    = fake("gh"+"p_", "aB3dE6", 6)
	fakeGitHubPAT = fake("github"+"_pat_", "11AbCdEf", 5)
	fakeAWS       = "AK" + "IA" + "Q4ZEXAMPLE7FAKE9"
	fakeStripe    = fake("sk"+"_live_", "4eC39HqLyjWDarjt", 2)
	fakeSlack     = fake("xo"+"xb-", "1234-abcd", 3)
	fakeGoogle    = "AI" + "za" + strings.Repeat("Sy0_x-", 5) + "abcde"
	fakeJWT       = "ey" + "JhbGciOiJIUzI1NiJ9." + "ey" + "JzdWIiOiIxMjM0NTY3ODkwIn0." + "dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U"
	fakePEM       = "-----BEGIN " + "RSA PRIVATE KEY-----\nMIIEow...\n-----END RSA PRIVATE KEY-----"
)

func TestFindsCredentials(t *testing.T) {
	for _, c := range []struct{ name, text, kind string }{
		{"openai project key", "use " + fakeOpenAI + " for the demo", "API key (sk-)"},
		{"anthropic key", "ANTHROPIC_API_KEY=" + fakeAnthropic, "API key (sk-)"},
		{"github token", "token " + fakeGitHub, "GitHub token"},
		{"github fine-grained", fakeGitHubPAT, "GitHub token"},
		{"aws key id", "aws_access_key_id = " + fakeAWS, "AWS access key ID"},
		{"stripe", fakeStripe, "Stripe secret key"},
		{"slack", fakeSlack, "Slack token"},
		{"google", "key=" + fakeGoogle, "Google API key"},
		{"jwt", "Authorization: " + fakeJWT, "JSON Web Token"},
		{"pem rsa", fakePEM, "private key"},
		{"pem pkcs8", "-----BEGIN " + "PRIVATE KEY-----", "private key"},
		{"pem openssh", "-----BEGIN " + "OPENSSH PRIVATE KEY-----", "private key"},
		{"pgp", "-----BEGIN " + "PGP PRIVATE KEY BLOCK-----", "private key"},
		{"bearer header", "curl -H 'Authorization: Bearer abc123def456ghi789jkl0'", "bearer token"},
		{"password=", "connect with password=hunter2 to the box", "password"},
		{"PASSWORD = quoted", `PASSWORD = "correct-horse-9"`, "password"},
		{"password: yaml", "password: s3cretValue", "password"},
		{"password: json", `{"password": "Tr0ub4dor&3"}`, "password"},
		{"url credentials", "postgres://app:Xk29fq@db.example.com/brain", "password in a URL"},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := Kinds(c.text)
			if !slices.Contains(got, c.kind) {
				t.Fatalf("Kinds(%q) = %v, want %q", c.text, got, c.kind)
			}
			red := Redact(c.text)
			if strings.Contains(red, "[redacted") == false {
				t.Fatalf("Redact left it alone: %q", red)
			}
			if len(Find(red)) != 0 {
				t.Fatalf("redacted text still matches: %q -> %v", red, Find(red))
			}
		})
	}
}

// Ordinary words and prose of the same shape are not credentials. A bare
// "sk-" matched "risk-free" in v0.2 (PRD 10.3).
func TestIgnoresOrdinaryText(t *testing.T) {
	for _, text := range []string{
		"A risk-free trial may lift sign-ups.",
		"The task-force met; desk-based research is done.",
		"sk-learn-style-pipelines-are-easy-to-read",
		"We use AKIA as an example prefix in docs.",
		"ghp_ tokens are classic GitHub tokens.",
		"The password reset flow confuses users.",
		"password: rotate it monthly",
		"Set password=$DB_PASSWORD in the env file, or password=<your-password>.",
		"postgres://user:password@localhost/db",
		"Bearer authentication-is-required-for-the-mcp-endpoint",
		"-----BEGIN CERTIFICATE-----",
		"eyJ is how a JWT starts.",
		"https://nomiso.example.com/mcp?x=1",
	} {
		if got := Find(text); len(got) != 0 {
			t.Errorf("Find(%q) = %v, want none", text, got)
		}
		if Redact(text) != text {
			t.Errorf("Redact changed ordinary text %q", text)
		}
	}
}

func TestRedactKeepsTheRest(t *testing.T) {
	text := "before " + fakeGitHub + " middle password=hunter2 after"
	got := Redact(text)
	want := "before [redacted GitHub token] middle [redacted password] after"
	if got != want {
		t.Fatalf("Redact = %q\nwant      %q", got, want)
	}
	if k := Kinds(text); !slices.Equal(k, []string{"GitHub token", "password"}) {
		t.Fatalf("Kinds = %v", k)
	}
}

func TestOverlappingFindingsRedactedOnce(t *testing.T) {
	// A JWT after "Bearer" matches two patterns.
	text := "Authorization: Bearer " + fakeJWT + " end"
	if n := len(Find(text)); n < 2 {
		t.Fatalf("want overlapping findings, got %d", n)
	}
	got := Redact(text)
	if strings.Count(got, "[redacted") != 1 || !strings.HasSuffix(got, " end") || strings.Contains(got, "eyJ") {
		t.Fatalf("Redact = %q", got)
	}
}
