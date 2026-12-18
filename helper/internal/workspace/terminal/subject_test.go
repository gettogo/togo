package terminal

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSubjectOf(t *testing.T) {
	for _, c := range []struct{ prompt, want string }{
		{"fix the flaky parser test", "fix the flaky parser test"},
		{"  fix   the\tparser  ", "fix the parser"},
		{"\n\n# Fix the parser\n\nIt fails on empty input.", "Fix the parser"},
		{"> quoted ask\nmore", "quoted ask"},
		{"- [ ] add a --verbose flag", "add a --verbose flag"},
		{"1. rename `parseArgs` to **parseFlags**", "rename parseArgs to parseFlags"},
		{"see [the docs](https://example.com/x) first", "see the docs first"},
		{"```go\nfunc main() {}\n```\nwhy does this panic?", "why does this panic?"},
		{"    indented code\nexplain it", "explain it"},
		{"/model opus", ""},
		{"/review check the auth flow", ""},
		{"/Users/me/Desktop/shot.png what is wrong here", "shot.png what is wrong here"},
		{"'/Users/me/My Shots/a.png'", "a.png"},
		{`/Users/me/My\ Shots/a.png explain`, "a.png explain"},
		{"compare ./src/a/b.go and ~/proj/c.go.", "compare b.go and c.go."},
		{"[Image #1] why is the button grey", "why is the button grey"},
		{"<system-reminder>The date is today.</system-reminder>", ""},
		{"<environment_context>\n<cwd>/p</cwd>\n</environment_context>\nadd tests", "add tests"},
		{"<div> is not centred", "<div> is not centred"},
		{"use my key sk-ant-api03-abcdefghijklmnop to call it", "use my key to call it"},
		{"token ghp_abcdefghijklmnopqrstuvwxyz0123", ""},
		{"--password FictionalMarker\nfix the tests", "fix the tests"},
		{"**password:** FictionalMarker", ""},
		{"password = FictionalMarker", ""},
		{"my password is swordfish", ""},
		{"the db password hunter2 fails", ""},
		{"fix the password reset form", "fix the password reset form"},
		{"token refresh breaks after an hour", "token refresh breaks after an hour"},
		{"tune the tokenizer and max_tokens = 5", ""},
		{"Passwort: geheim123\nfix the tests", "fix the tests"},
		{"la contraseña es gato", ""},
		{"mot de passe = chat", ""},
		{"senha: gato", ""},
		{"clave = gato", ""},
		{"Kennwort ist Katze", ""},
		{"die Länge des Passwortes prüfen", "die Länge des Passwortes prüfen"},
		{"cambia la contraseña del usuario", "cambia la contraseña del usuario"},
		{"la clave estaba mal", "la clave estaba mal"},
		{"<system-reminder>setup</system-reminder>\n    FictionalMarker\nFix the tests", "Fix the tests"},
		{"Please inspect (/tmp/FictionalMarker/project/log.txt)", "Please inspect (log.txt)"},
		{"Check file:///tmp/FictionalMarker/project/log.txt", "Check log.txt"},
		{"try hunter2 and a1b2c3d4e5f6a7b8c9d0e1f2 here", "try hunter2 and here"},
		{"export OPENAI_API_KEY=abc123", ""},
		{"internationalization of task-management-service", "internationalization of task-management-service"},
		{"fix __init__.py imports", "fix __init__.py imports"},
		{"set primary_key=True on PROJ-1234 at 100%!", "set primary_key=True on PROJ-1234 at 100%!"},
		{"12345\n---\nok go", "ok go"},
		{"🔥🔥🔥\nmake it fast 🚀", "make it fast 🚀"},
		{"أصلح اختبار المحلل", "أصلح اختبار المحلل"},
		{"fix" + string(rune(0x202e)) + "this\u0007 now", "fixthis now"},
		{"", ""},
		{"   \n\t\n", ""},
	} {
		if got := subjectOf(c.prompt); got != c.want {
			t.Errorf("subjectOf(%q) = %q, want %q", c.prompt, got, c.want)
		}
	}
}

func TestSubjectCut(t *testing.T) {
	long := "make the conversation list show what each job is about instead of the agent name everywhere"
	got := subjectOf(long)
	if got != "make the conversation list show what each job is about…" {
		t.Fatalf("cut %q", got)
	}
	word := strings.Repeat("ab", 40)
	if got := subjectOf(word); utf8.RuneCountInString(got) != subjectRunes+1 || !strings.HasSuffix(got, "…") {
		t.Fatalf("a long word: %q", got)
	}
	got = strings.TrimSuffix(subjectOf("say xy"+strings.Repeat("\U0001F468"+zwj+"\U0001F469"+zwj+"\U0001F467", 30)), "…")
	if n := utf8.RuneCountInString(strings.TrimPrefix(got, "say xy")); !utf8.ValidString(got) || n%5 != 0 {
		t.Fatalf("an emoji was cut in half: %q", got)
	}
	got = strings.TrimSuffix(subjectOf("flag "+strings.Repeat("🇩🇪", 40)), "…")
	if n := utf8.RuneCountInString(strings.TrimPrefix(got, "flag ")); n%2 != 0 {
		t.Fatalf("a flag was cut in half: %q", got)
	}
	rtl := strings.Repeat("اختبار ", 20)
	if got := subjectOf(rtl); !strings.HasSuffix(got, "اختبار…") {
		t.Fatalf("right-to-left text: %q", got)
	}
}

func TestCleanTitle(t *testing.T) {
	for _, c := range []struct{ title, want string }{
		{"Fix the parser test", "Fix the parser test"},
		{"  Parser\n fix" + string(rune(0x202e)) + " ", "Parser fix"},
		{"Deploy with sk-ant-api03-abcdefghijklmnop", "Deploy with"},
		{"please review FictionalMarker123456", "please review"},
		{"Store the password is swordfish note", ""},
		{strings.Repeat("a ", 150), strings.TrimSpace(strings.Repeat("a ", 100)) + "…"},
	} {
		if got := cleanTitle(c.title); got != c.want {
			t.Errorf("cleanTitle(%q) = %q, want %q", c.title, got, c.want)
		}
	}
}

// zwj joins the people of a family emoji.
var zwj = string(rune(0x200d))

// A secret's name given a value is no title in whatever form it is
// written: an identifier, a sentence, markdown, quotes, another language.
// The same rule reads prompts and agents' titles. Only a plain sentence,
// the name followed by ordinary lower-case words, stays.
func TestSecretInAnyForm(t *testing.T) {
	for _, f := range []struct {
		name  string
		clean func(string) string
	}{{"prompt", subjectOf}, {"agent", cleanTitle}} {
		for _, label := range []string{"DB_PASSWORD = ", "The service_token is ", "__password__: ", "**Passwort**: ",
			`"contraseña": `, "password: ", "--password ", "apiKey ", "the private key was ", "set the Token to "} {
			if got := f.clean(label + "FictionalMarker"); strings.Contains(got, "FictionalMarker") {
				t.Errorf("%s: %q kept the value: %q", f.name, label, got)
			}
		}
		for _, plain := range []string{"fix the password reset form", "token refresh breaks after an hour",
			"la clave estaba mal", "cambia la contraseña del usuario"} {
			if got := f.clean(plain); got != plain {
				t.Errorf("%s: %q became %q", f.name, plain, got)
			}
		}
	}
}

// A value may stand in front of the name it is given to ("use hunter2 as
// the password"), and a token shaped like a value anywhere in a line that
// names a secret makes it no title. Plain sentences, also with a file name
// or a capital word in them, stay.
func TestSecretValueInFront(t *testing.T) {
	for _, f := range []struct {
		name  string
		clean func(string) string
	}{{"prompt", subjectOf}, {"agent", cleanTitle}} {
		for _, line := range []string{"use hunter2 as the password", "hunter2 is the password", "set Tr0ub4dor as my API key",
			"admin:hunter2 are the credentials", "Swordfish es la contraseña", "the token for the bot, then deploy xK9q2"} {
			if got := f.clean(line); got != "" {
				t.Errorf("%s: %q kept as %q", f.name, line, got)
			}
		}
		for _, plain := range []string{"Fix the password reset form", "Fix token refresh in LoginView.swift",
			"Add a secrets manager to the API", "Rename the password field", "Use it as the password store"} {
			if got := f.clean(plain); got != plain {
				t.Errorf("%s: %q became %q", f.name, plain, got)
			}
		}
	}
}

// Lines are judged with their neighbours: a value on the line after one
// that gives it, a label and a value clean alone but not together, digits
// alone, and markdown inside a name. A line keeps its subject when only
// the next one is a secret's line of its own.
func TestSecretOverLines(t *testing.T) {
	for _, f := range []struct {
		name  string
		clean func(string) string
	}{{"prompt", subjectOf}, {"agent", cleanTitle}} {
		for _, text := range []string{"database password is:\nFictionalMarker", "FictionalMarker\nis the password",
			"token for the app:\nFictionalMarker", "password for the wifi, 00000000", "my **pass**word = FictionalMarker",
			"DB_PASSWORD\nFictionalMarker", "FictionalMarker\nis the DB_PASSWORD", "export DB_PASSWORD=\\\nFictionalMarker"} {
			if got := f.clean(text); strings.Contains(got, "FictionalMarker") || strings.Contains(got, "0000") {
				t.Errorf("%s: %q kept as %q", f.name, text, got)
			}
		}
	}
	if got := subjectOf("Fix the login\nThe password is wrong"); got != "Fix the login" {
		t.Errorf("a line before a secret's own line: %q", got)
	}
}
