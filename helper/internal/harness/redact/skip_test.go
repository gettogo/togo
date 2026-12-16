package redact

import (
	"encoding/json"
	"strings"
	"testing"
)

// secrets holds at least one secret for every pattern String runs.
var secrets = []string{
	"-----BEGIN RSA PRIVATE KEY-----\nMIIEabc\n-----END RSA PRIVATE KEY-----", "-----BEGIN PRIVATE KEY-----\nMIIE",
	"sk-ant-api03-AAAA_bbbb-cc", "sk-abcdefghijklmnop1234", "sk_live_abcdefghijklmnop12", "rk_test_abcdefghijklmnop12",
	"npm_" + strings.Repeat("a1", 16), "glpat-" + strings.Repeat("x", 22), "hf_" + strings.Repeat("Ab", 16),
	"ASIA" + strings.Repeat("Q7", 8), "ghp_abcdefghijklmnopqrstuvwxyz0123", "gho_abcdefghijklmnopqrstuv",
	"ghu_abcdefghijklmnopqrstuv", "ghs_abcdefghijklmnopqrstuv", "ghr_abcdefghijklmnopqrstuv",
	"github_pat_11ABCDEFG0123456789_abcdef", "xoxb-1234-5678-abcdefgh", "xapp-1-A0123-abcdef", "AKIAABCDEFGHIJKLMNOP",
	"AIza" + strings.Repeat("x", 35), "eyJhbGciOi.eyJzdWIiOi.sig-nature", "ya29.a0AfH6SMBabc",
	"Bearer abcdefghijklmnop.qrs", "basic dXNlcjpwYXNzd29yZA==",
	"https://x.test/cb?code=abc123&state=1", "https://x.test/#access_token=xyz&x=1", "?api_key=1234", "&key=zzzz",
	"?password=pw", "?secret=s3", "?client_secret=s3", "?refresh_token=r&id_token=i",
	"OPENAI_API_KEY=abc123", "MY_SECRET=x1", `GH_TOKEN="x y"`, "DB_PASSWORD='p w'", "X_PASSWD=p1", "PRIVATE_KEY=p1",
	"ACCESS_KEY=p1", "CREDENTIAL=c1", "COOKIE=c1", "NPM_AUTH=a1", "AUTH_TOKEN_X=y1", "SOME_KEY=v1", "apikey=v1",
	"db_password=hunter2", "client_secret=abc",
	"run --api-key VALUE1", "run --token=VAL2", "run -secret x3", "run --password 'p 4'", "run --passwd p5",
	"run --auth-token t6", "run --access_token t7", "run --client-secret s8",
	"postgres://user:pass@host/db", "redis://u:pw@cache:6379",
	"x-api-key: abc", "Authorization: Basic abcdefghijklm", "curl -H \"Cookie: a=b\"", "set-cookie: x=1",
	"x-auth-token: t", "x-goog-api-key: k", "proxy-authorization: p", "api-key: k", "authorization: Bearer abcdefghijklmnop",
	`"apiKey": "v1"`, `'client_secret': 'v2'`, `"token": abc`, `"password":"p"`, `"private_key": "k"`, `"access-key": "k"`,
	`"credentials": "c"`, `api_key = "v"`, `secret = 'x'`, "password: hunter2long", "  - api_key: abcdefgh",
	"db.password: correcthorse", "Token: abcdefghijkl",
}

// folded writes k and s as the letters a case-insensitive pattern takes
// for them: the Kelvin sign and the long s.
func folded(s string, all bool) string {
	n := 1
	if all {
		n = -1
	}
	s = strings.Replace(s, "k", "K", n)
	s = strings.Replace(s, "K", "K", n)
	s = strings.Replace(s, "s", "ſ", n)
	return strings.Replace(s, "S", "ſ", n)
}

func variants(x string) []string {
	mid := len(x) / 2
	return []string{x, strings.ToUpper(x), strings.ToLower(x), folded(x, false), folded(x, true),
		folded(strings.ToUpper(x), true), x + " end", "start " + x, x + x, x + " " + x, x + "\n" + x,
		x[:mid] + "\n" + x[mid:], "\n" + x + "\n", "\t" + x + "\r\n", "é" + x + "é", "[redacted]" + x}
}

func same(t *testing.T, in string) {
	t.Helper()
	if got, want := String(in), oldString(in); got != want {
		t.Fatalf("String(%q) = %q, before %q", in, got, want)
	}
	if got, want := Tokens(in), oldTokens(in); got != want {
		t.Fatalf("Tokens(%q) = %q, before %q", in, got, want)
	}
}

// Skipping a pattern that cannot match changes nothing: for every secret
// shape, in upper case, with folded letters, at either end, next to
// another, and over line breaks, String gives what it gave before.
func TestSkippingChangesNothingOnSecrets(t *testing.T) {
	for _, x := range secrets {
		if oldString(x) == x {
			t.Errorf("%q is not a secret to String", x)
		}
		for _, v := range variants(x) {
			same(t, v)
		}
	}
	for _, a := range secrets {
		for _, b := range secrets {
			same(t, a+b)
			same(t, a+" "+b)
			same(t, a+"\n"+b)
		}
	}
}

// The same holds for every line of every recorded session in the
// repository, whole and string by string.
func TestSkippingChangesNothingOnRecordedSessions(t *testing.T) {
	lines := corpus(t)
	for _, line := range lines {
		same(t, line)
		var v any
		if json.Unmarshal([]byte(line), &v) == nil {
			walkStrings(v, func(s string) { same(t, s) })
		}
	}
	t.Logf("%d recorded lines", len(lines))
}

func walkStrings(v any, f func(string)) {
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			f(k)
			walkStrings(val, f)
		}
	case []any:
		for _, val := range x {
			walkStrings(val, f)
		}
	case string:
		f(x)
	}
}

func FuzzSkippingChangesNothing(f *testing.F) {
	for _, x := range secrets {
		f.Add(x)
		f.Add(folded(strings.ToUpper(x), true))
	}
	f.Add("the agent said: token budget is fine, key: value")
	f.Fuzz(func(t *testing.T, s string) { same(t, s) })
}
